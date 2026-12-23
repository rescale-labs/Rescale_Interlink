package wailsapp

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rescale/rescale-int/internal/config"
	"github.com/rescale/rescale-int/internal/core"
)

// A transfer that starts warms the proxy up first, for as long as 15 seconds.
// Until it is done the user can still type a new key, read the settings and
// test the connection.
func TestSettingsAnswerWhileAProxyWarmupHangs(t *testing.T) {
	warming, release := make(chan struct{}), make(chan struct{})
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if requests.Add(1) == 1 {
			close(warming)
			<-release
		}
		w.WriteHeader(http.StatusProxyAuthRequired)
	}))
	defer proxy.Close()

	engine, err := core.NewEngine(&config.Config{
		APIKey: "first", APIBaseURL: "https://platform.rescale.com",
		ProxyMode: "basic", ProxyHost: "127.0.0.1", ProxyPort: proxy.Listener.Addr().(*net.TCPAddr).Port,
	})
	if err != nil {
		t.Fatal(err)
	}
	app := &App{engine: engine}
	ctx, cancel := context.WithCancel(context.Background())
	warmed := make(chan struct{})
	go func() { defer close(warmed); engine.TransferService().WarmCredentialCache(ctx) }()
	defer func() { cancel(); close(release); <-warmed }()
	<-warming

	answered := make(chan struct{})
	go func() {
		defer close(answered)
		app.changeConfig(func(cfg *config.Config) { cfg.APIKey = "second" })
		for engine.API().GetConfig().APIKey != "second" {
			time.Sleep(time.Millisecond)
		}
		app.GetConfig()
		app.TestConnection()
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the settings and the connection test waited for a proxy warm-up")
	}
}
