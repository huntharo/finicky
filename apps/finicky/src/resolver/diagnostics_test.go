package resolver_test

import (
	"bytes"
	"encoding/json"
	"finicky/diagnostics"
	"finicky/resolver"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dop251/goja"
)

func TestResolverTimingAndURLPrivacy(t *testing.T) {
	vm := jsVM(t, `({ defaultBrowser: "Safari", handlers: [{
		match: function(url) { var start = Date.now(); while (Date.now() - start < 100) {} return false; },
		browser: "Safari"
	}] })`)
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	t.Setenv("FINICKY_DIAGNOSTICS", "1")
	trace := diagnostics.Begin("apple_event")
	result, err := resolver.ResolveURLWithTrace(vm, "https://example.com/private?token=SECRET", &resolver.OpenerInfo{WindowTitle: "SECRET_TITLE"}, false, trace)
	trace.Finish(true, err != nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.URL, "SECRET") {
		t.Fatal("routing must preserve the actual URL")
	}
	if strings.Contains(output.String(), "SECRET") {
		t.Fatalf("private input leaked: %s", output.String())
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != "Dispatch timing" {
			continue
		}
		found = true
		stages := record["stages_ms"].(map[string]interface{})
		if stages["javascript"].(float64) < 90 {
			t.Fatalf("matcher delay missing from JS stage: %v", stages)
		}
		if stages["short_url"].(float64) > 90 {
			t.Fatalf("matcher delay misattributed to network: %v", stages)
		}
	}
	if !found {
		t.Fatal("missing timing summary")
	}
}

// Real dispatches now share the VM with HTTP test requests. Keep lock contention
// separate from JavaScript execution when carrying diagnostics onto that path.
func TestResolverTimingSeparatesVMWait(t *testing.T) {
	vm := jsVM(t, `({ defaultBrowser: "Safari" })`)
	var output bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&output, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	t.Setenv("FINICKY_DIAGNOSTICS", "1")

	locked, release, unlocked := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		_ = vm.Run(func(*goja.Runtime) error {
			close(locked)
			<-release
			return nil
		})
		close(unlocked)
	}()
	<-locked
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		trace := diagnostics.Begin("apple_event")
		close(started)
		_, err := resolver.ResolveURLWithTrace(vm, "https://example.com/", nil, false, trace)
		trace.Finish(true, err != nil, false)
		done <- err
	}()
	<-started
	time.Sleep(100 * time.Millisecond)
	close(release)
	<-unlocked
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	var record struct {
		Stages map[string]float64 `json:"stages_ms"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &record); err != nil {
		t.Fatal(err)
	}
	if record.Stages["vm_wait"] < 50 {
		t.Fatalf("VM lock delay missing from wait stage: %v", record.Stages)
	}
	if record.Stages["javascript"] >= record.Stages["vm_wait"] {
		t.Fatalf("VM lock delay attributed to JavaScript: %v", record.Stages)
	}
}
