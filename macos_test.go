package main

import (
	"fmt"
	"net"
	"net/http"
	"reflect"
	"testing"
	"time"
)

func TestFilterLaunchArgs(t *testing.T) {
	in := []string{"Pasalo", "-psn_0_1234567", "--port=47625", "/Users/ana/foto.png", "-psn_0_99"}
	got := filterLaunchArgs(in)
	want := []string{"Pasalo", "--port=47625", "/Users/ana/foto.png"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("filterLaunchArgs = %#v, want %#v", got, want)
	}
	if gotEmpty := filterLaunchArgs(nil); len(gotEmpty) != 0 {
		t.Fatalf("filterLaunchArgs(nil) = %#v, want empty", gotEmpty)
	}
}

func TestParseClipboardPathsJSON(t *testing.T) {
	raw := []byte(`["/Users/ana/Desktop/foto 1.jpg", "/Users/ana/Movies/Edición Final", "", "/Users/ana/Desktop/foto 1.jpg"]`)
	got := parseClipboardPathsJSON(raw)
	want := []string{"/Users/ana/Desktop/foto 1.jpg", "/Users/ana/Movies/Edición Final"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseClipboardPathsJSON = %#v, want %#v", got, want)
	}
	if gotBad := parseClipboardPathsJSON([]byte("not json")); len(gotBad) != 0 {
		t.Fatalf("expected empty slice on invalid JSON, got %#v", gotBad)
	}
	if gotEmpty := parseClipboardPathsJSON([]byte("[]")); len(gotEmpty) != 0 {
		t.Fatalf("expected empty slice on [], got %#v", gotEmpty)
	}
}

func TestCleanDeviceHostname(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"MacBook-Pro-de-Juan.local", "MacBook-Pro-de-Juan"},
		{"iMac.LOCAL", "iMac"},
		{"  PC-Bogota  ", "PC-Bogota"},
		{".local", "Mi equipo"},
		{"", "Mi equipo"},
	}
	for _, tc := range cases {
		if got := cleanDeviceHostname(tc.in); got != tc.want {
			t.Errorf("cleanDeviceHostname(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHasActiveTransfer(t *testing.T) {
	a := newTestApp(t, "ActiveCheck")
	if a.hasActiveTransfer() {
		t.Fatalf("expected hasActiveTransfer() == false initially")
	}
	tr := &Transfer{ID: "t1", Status: "active"}
	a.addTransfer(tr)
	if !a.hasActiveTransfer() {
		t.Fatalf("expected hasActiveTransfer() == true when transfer is active")
	}
	a.mu.Lock()
	tr.Status = "done"
	a.mu.Unlock()
	if a.hasActiveTransfer() {
		t.Fatalf("expected hasActiveTransfer() == false when transfer is done")
	}
}

func TestQuitEndpointRequiresTokenAndClosesQuit(t *testing.T) {
	a := newTestApp(t, "QuitEndpoint")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	tok := "tok-quit-mac"
	ui := newUIServer(a, tok)
	ui.serve(ln)
	base := fmt.Sprintf("http://127.0.0.1:%d", ui.port)

	// Sin token debe devolver 401
	resp, err := http.Post(base+"/api/quit", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("POST /api/quit sin token = %d, esperaba 401", resp.StatusCode)
	}

	// Con token válido cierra ui.quit
	req, _ := http.NewRequest("POST", base+"/api/quit", nil)
	req.Header.Set("X-Pasalo-Token", tok)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("POST /api/quit con token = %d, esperaba 200", resp.StatusCode)
	}
	select {
	case <-ui.quit:
	case <-time.After(time.Second):
		t.Fatalf("ui.quit no se cerró tras POST /api/quit")
	}
}
