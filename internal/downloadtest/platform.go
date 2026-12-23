package downloadtest

import (
	"bytes"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/api"
	"github.com/rescale/rescale-int/internal/cloud/providers/testsupport"
	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/crypto" // package name is 'encryption'
	inthttp "github.com/rescale/rescale-int/internal/http"
	"github.com/rescale/rescale-int/internal/models"
)

// The job and the folder hold the same files. The folder's ID is the name
// auto-download gives the job's local folder, so every front end started in one
// place writes to one path.
const (
	JobID    = "JOB1"
	FolderID = "job_" + JobID
)

// File is a file of the job.
type File struct {
	ID, Name string
	Lost     bool // the storage has no object for it
}

// Content is what the file holds.
func (f File) Content() string { return "<" + f.ID + ">" }

// Platform is a Rescale platform with one job, its folder, and the storage that
// holds their files, for one scenario of one front end.
type Platform struct {
	Client   *api.Client
	Root     string // the local folder the download is started in
	Dir      string // the folder in Root the files go to
	Files    []File
	Together bool // the files are downloaded at the same time, so each needs a worker

	mu    sync.Mutex
	asked map[string]int // requests for each object
	alone time.Time      // when a download stops waiting for the others
}

// New starts a platform with files for a test that is not one of the table's.
func New(t *testing.T, files ...File) *Platform {
	t.Helper()
	return newPlatform(t, scenario{remote: files})
}

// newPlatform starts the platform. Every request goes to a server on this
// machine: the API's to one, and the storage's, whatever host they are meant
// for, to the other.
func newPlatform(t *testing.T, s scenario) *Platform {
	t.Helper()
	root := t.TempDir()
	p := &Platform{Root: root, Dir: filepath.Join(root, FolderID), Files: s.remote, Together: s.together,
		asked: map[string]int{}, alone: time.Now().Add(5 * time.Second)}

	var listed []models.JobFile
	var entries []map[string]any
	mux := http.NewServeMux()
	serve := func(pattern string, body any) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(body)
		})
	}
	for _, f := range p.Files {
		sum := sha512.Sum512([]byte(f.Content()))
		file := models.JobFile{
			ID: f.ID, Name: f.Name, DecryptedSize: int64(len(f.Content())), Path: f.ID,
			EncodedEncryptionKey: encryption.EncodeBase64(make([]byte, encryption.KeySize)),
			PathParts:            &models.CloudFilePathParts{Container: "bucket", Path: f.ID},
			Storage:              &models.CloudFileStorage{ID: "STORAGE1", StorageType: "S3Storage", ConnectionSettings: models.ConnectionSettings{Region: "us-east-1"}},
			FileChecksums:        models.FileChecksums{{HashFunction: "sha512", FileHash: hex.EncodeToString(sum[:])}},
		}
		listed = append(listed, file)
		entries = append(entries, map[string]any{"type": "file", "item": file})
		serve("GET /api/v3/files/"+f.ID+"/", file)
	}
	serve("GET /api/v2/jobs/"+JobID+"/files/", map[string]any{"results": listed})
	serve("GET /api/v3/folders/"+FolderID+"/contents/", map[string]any{"results": entries})
	serve("GET /api/v3/users/me/", models.UserProfile{Email: "user@example.com", DefaultStorage: models.StorageInfo{StorageType: "S3Storage"}})
	serve("POST /api/v3/credentials/", models.S3Credentials{StorageType: "S3Storage", AccessKeyID: "FAKEKEY", SecretKey: "FAKESECRET", SessionToken: "FAKETOKEN"})
	serve("/api/v3/jobs/"+JobID+"/tags/", []api.JobTag{})
	apiServer := httptest.NewServer(mux)
	t.Cleanup(apiServer.Close)
	storage := httptest.NewTLSServer(http.HandlerFunc(p.serveObject))
	t.Cleanup(storage.Close)

	// Storage clients are shared by all callers with the same proxy settings.
	// These settings are this package's alone, so the client changed here is
	// one that nothing else uses.
	cfg := &config.Config{APIBaseURL: apiServer.URL, APIKey: "test-key", ProxyMode: "no-proxy", NoProxy: "downloadtest"}
	client, err := inthttp.CreateOptimizedClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	original := client.Transport
	client.Transport = testsupport.RedirectingHTTPClient(storage.Listener.Addr().String()).Transport
	t.Cleanup(func() {
		client.CloseIdleConnections()
		client.Transport = original
	})
	p.Client = api.NewClientForTest(cfg)
	return p
}

// serveObject answers for a file's object as S3 does, encrypted as an upload
// leaves it there.
func (p *Platform) serveObject(w http.ResponseWriter, r *http.Request) {
	id := path.Base(r.URL.Path)
	if p.Together {
		p.keepStep(id)
	}
	for _, f := range p.Files {
		if f.ID != id || f.Lost {
			continue
		}
		iv := make([]byte, encryption.IVSize)
		encryptor, err := encryption.NewCBCStreamingEncryptorWithKey(make([]byte, encryption.KeySize), iv, iv)
		if err != nil {
			break
		}
		object, _ := encryptor.EncryptPart([]byte(f.Content()), true)
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("x-amz-meta-streamingformat", "cbc")
		w.Header().Set("x-amz-meta-iv", encryption.EncodeBase64(iv))
		http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(object))
		return
	}
	w.WriteHeader(http.StatusNotFound)
}

// keepStep holds a request for an object until the others have been asked for as
// often. A download looks for a local file before its first request and creates
// its own before its last, so none finds another's finished file or empties it,
// whatever the timing. A machine with too little memory for two workers takes
// the files one by one, and is let through after a while.
func (p *Platform) keepStep(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.asked[id]++
	step := p.asked[id]
	behind := func(f File) bool { return p.asked[f.ID] < step }
	for slices.ContainsFunc(p.Files, behind) && time.Now().Before(p.alone) {
		p.mu.Unlock()
		time.Sleep(time.Millisecond)
		p.mu.Lock()
	}
}
