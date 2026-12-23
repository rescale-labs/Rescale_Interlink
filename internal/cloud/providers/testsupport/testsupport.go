// Package testsupport holds the fixtures the S3 and Azure pre-encrypt upload
// tests share. Both providers stage a pre-encrypted file in chunks against a
// fake endpoint, so they need the same redirecting HTTP client, the same
// position-dependent payload, the same multi-threaded transfer handle and the
// same on-disk resume state — stated here once instead of once per provider.
// The S3 and CLI tests of a rejected signature share its fake S3 answer, and
// both providers' tests of a small download a server whose answer breaks off.
package testsupport

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/tls"
	"encoding/json"
	"encoding/xml"
	"net"
	nethttp "net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/rescale/rescale-int/internal/cloud/state"
	"github.com/rescale/rescale-int/internal/constants"
	"github.com/rescale/rescale-int/internal/crypto" // package name is 'encryption'
	"github.com/rescale/rescale-int/internal/resources"
	internaltransfer "github.com/rescale/rescale-int/internal/transfer"
)

// RedirectingHTTPClient sends every request to addr whatever hostname the SDK
// resolved. The provider refreshes credentials before every attempt, and that
// rebuilds the SDK client against the real endpoint template, so overriding
// only the first client's endpoint would point the second call at the real
// storage service.
func RedirectingHTTPClient(addr string) *nethttp.Client {
	return &nethttp.Client{
		Transport: &nethttp.Transport{
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
	}
}

// Changing is base with each request changed by change after it is signed, as a
// proxy or security software on the way changes it.
func Changing(base nethttp.RoundTripper, change func(*nethttp.Request)) nethttp.RoundTripper {
	return roundTripFunc(func(r *nethttp.Request) (*nethttp.Response, error) {
		r = r.Clone(r.Context())
		change(r)
		return base.RoundTrip(r)
	})
}

type roundTripFunc func(*nethttp.Request) (*nethttp.Response, error)

func (f roundTripFunc) RoundTrip(r *nethttp.Request) (*nethttp.Response, error) { return f(r) }

// S3SignatureMismatch answers every request as S3 answers one whose signature
// it cannot match: 403, and a body with the caller's access key ID and
// signature and S3's canonical request, which is the request as it arrived,
// session token and all. edit, if not nil, rewrites the canonical request; ""
// leaves it out.
func S3SignatureMismatch(edit func(canonical string) string) nethttp.HandlerFunc {
	return func(w nethttp.ResponseWriter, r *nethttp.Request) {
		auth := r.Header.Get("Authorization")
		_, keyID, _ := strings.Cut(auth, "Credential=")
		keyID, _, _ = strings.Cut(keyID, "/")
		_, signed, _ := strings.Cut(auth, "SignedHeaders=")
		signed, _, _ = strings.Cut(signed, ",")
		_, signature, _ := strings.Cut(auth, "Signature=")
		lines := []string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery}
		for _, name := range strings.Split(signed, ";") {
			value := strings.Join(r.Header.Values(name), ",")
			if name == "host" {
				value = r.Host
			}
			lines = append(lines, name+":"+value)
		}
		canonical := strings.Join(append(lines, "", signed, r.Header.Get("X-Amz-Content-Sha256")), "\n")
		if edit != nil {
			canonical = edit(canonical)
		}
		w.WriteHeader(nethttp.StatusForbidden)
		_ = xml.NewEncoder(w).Encode(struct {
			XMLName                                          xml.Name `xml:"Error"`
			Code, Message, AWSAccessKeyId, SignatureProvided string
			CanonicalRequest                                 string `xml:",omitempty"`
		}{Code: "SignatureDoesNotMatch", AWSAccessKeyId: keyID, SignatureProvided: signature, CanonicalRequest: canonical,
			Message: "The request signature we calculated does not match the signature you provided. Check your key and signing method."})
	}
}

// BreaksFirstGet answers a HEAD with Body's size and every GET with Body as a
// whole object, except the first GET, which stops half way through the body and
// drops the connection. It counts the GETs, and those that asked for a range.
type BreaksFirstGet struct {
	Body         []byte
	Gets, Ranged atomic.Int32
}

func (b *BreaksFirstGet) ServeHTTP(w nethttp.ResponseWriter, r *nethttp.Request) {
	if r.Header.Get("Range") != "" || r.Header.Get("X-Ms-Range") != "" {
		b.Ranged.Add(1)
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(b.Body)))
	w.Header().Set("ETag", `"0x8DEXAMPLE"`)
	if r.Method == nethttp.MethodHead {
		return
	}
	if b.Gets.Add(1) > 1 {
		_, _ = w.Write(b.Body)
		return
	}
	_, _ = w.Write(b.Body[:len(b.Body)/2])
	w.(nethttp.Flusher).Flush()
	if conn, _, err := w.(nethttp.Hijacker).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// WriteTestFile writes size bytes of position-dependent data, so a chunk that
// lands at the wrong offset does not hash the same as the right one.
func WriteTestFile(t *testing.T, path string, size int64) []byte {
	t.Helper()
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*31 + 7)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}
	return data
}

// MultiThreadedHandle returns a transfer handle with more than one thread. The
// thread count comes from the pool's view of a large file, which is independent
// of how many bytes the test actually pushes through the reader.
func MultiThreadedHandle(t *testing.T) *internaltransfer.Transfer {
	t.Helper()
	resourceMgr := resources.NewManager(resources.Config{
		MaxThreads:   8,
		AutoScale:    true,
		CPUCores:     8,
		MemoryBudget: 8 * 1024 * 1024 * 1024,
	})
	handle := internaltransfer.NewManager(resourceMgr).AllocateTransfer(2*constants.LargeFile1GB, 1)
	if handle.GetThreads() <= 1 {
		t.Fatalf("expected a multi-threaded handle, got %d thread(s)", handle.GetThreads())
	}
	return handle
}

// WriteResumeState writes resumeState next to localPath, where the provider
// looks for it.
func WriteResumeState(t *testing.T, localPath string, resumeState *state.UploadResumeState) {
	t.Helper()
	data, err := json.Marshal(resumeState)
	if err != nil {
		t.Fatalf("failed to marshal resume state: %v", err)
	}
	if err := os.WriteFile(localPath+".upload.resume", data, 0600); err != nil {
		t.Fatalf("failed to write resume state: %v", err)
	}
}

// HKDFObject encrypts plaintext in the legacy per-part HKDF format (format
// version 1), partSize bytes to a part, under a fresh master key and file ID.
// Nothing uploads that format any more, but downloads still have to read it.
func HKDFObject(t *testing.T, plaintext []byte, partSize int64) (ciphertext, masterKey, fileID []byte) {
	t.Helper()
	masterKey, _ = encryption.GenerateKey()
	fileID, _ = encryption.GenerateKey() // same size as a key
	for index := int64(0); index*partSize < int64(len(plaintext)); index++ {
		part := plaintext[index*partSize : min((index+1)*partSize, int64(len(plaintext)))]
		key, iv, err := encryption.DerivePartKeyIV(masterKey, fileID, index)
		if err != nil {
			t.Fatalf("DerivePartKeyIV(%d): %v", index, err)
		}
		block, err := aes.NewCipher(key)
		if err != nil {
			t.Fatalf("aes.NewCipher: %v", err)
		}
		pad := aes.BlockSize - len(part)%aes.BlockSize
		padded := append(bytes.Clone(part), bytes.Repeat([]byte{byte(pad)}, pad)...)
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(padded, padded)
		ciphertext = append(ciphertext, padded...)
	}
	return ciphertext, masterKey, fileID
}
