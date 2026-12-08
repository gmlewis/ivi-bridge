package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProbeIVIIdentifiesPrinter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/status" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Strict-Transport-Security", "max-age=0")
		_, _ = w.Write([]byte(`{"status":"IDLE"}`))
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	if score := probeIVI(context.Background(), srv.Client(), host, time.Second); score < 2 {
		t.Fatalf("expected IVI-like server to be recognised, score=%d", score)
	}
}

func TestProbeIVIRejectsOtherServices(t *testing.T) {
	cases := []http.HandlerFunc{
		// Plain web server.
		func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("hello")) },
		// JSON service with a status field that doesn't look like the IVI.
		func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		},
	}
	for i, h := range cases {
		srv := httptest.NewServer(h)
		host := strings.TrimPrefix(srv.URL, "http://")
		if score := probeIVI(context.Background(), srv.Client(), host, time.Second); score != 0 {
			t.Errorf("case %d: expected rejection, got score=%d", i, score)
		}
		srv.Close()
	}
}

func TestStatusDiscoversPrinterWhenConfiguredHostIsEmpty(t *testing.T) {
	fake := httptest.NewServer(fakeIVIPrinter(t))
	defer fake.Close()

	ivi := NewIVIClient("auto", false, false, "")
	ivi.discoverFn = func(context.Context, string) (string, error) {
		return strings.TrimPrefix(fake.URL, "http://"), nil
	}

	st := ivi.Status(context.Background())
	if !st.Reachable || st.RawState != "IDLE" {
		t.Fatalf("expected discovered reachable printer, got %+v", st)
	}
	if got := ivi.URL(); got != fake.URL {
		t.Fatalf("expected URL %q, got %q", fake.URL, got)
	}
}

func TestUploadRetriesOnNewAddressAfterRediscovery(t *testing.T) {
	fake := httptest.NewServer(fakeIVIPrinter(t))
	defer fake.Close()

	ivi := NewIVIClient("http://127.0.0.1:1", false, false, "")
	ivi.discoverFn = func(context.Context, string) (string, error) {
		return strings.TrimPrefix(fake.URL, "http://"), nil
	}

	text, err := ivi.Upload(context.Background(), "part.gcode", []byte("G28\n"))
	if err != nil {
		t.Fatalf("upload after rediscovery: %v", err)
	}
	if !strings.Contains(text, "success") {
		t.Fatalf("unexpected upload response %q", text)
	}
	if got := ivi.URL(); got != fake.URL {
		t.Fatalf("expected URL %q, got %q", fake.URL, got)
	}
}

func fakeIVIPrinter(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status":
			w.Header().Set("Access-Control-Allow-Origin", "*")
			_, _ = w.Write([]byte(`{"status":"IDLE"}`))
		case "/api/v1/upload":
			_ = r.ParseMultipartForm(10 << 20)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("Upload successfully"))
		default:
			http.NotFound(w, r)
		}
	})
}

func TestScanNetworkClampsWideSubnets(t *testing.T) {
	n := scanNetwork(net.IPv4(10, 1, 2, 3), net.CIDRMask(8, 32))
	if n == nil || n.String() != "10.1.2.0/24" {
		t.Fatalf("expected /24 clamp around host, got %v", n)
	}
	n = scanNetwork(net.IPv4(192, 168, 4, 130), net.CIDRMask(25, 32))
	if n == nil || n.String() != "192.168.4.128/25" {
		t.Fatalf("expected narrow subnet preserved, got %v", n)
	}
	if n := scanNetwork(net.IPv4(100, 64, 0, 1), net.CIDRMask(32, 32)); n != nil {
		t.Fatalf("expected /32 to be skipped, got %v", n)
	}
}

func TestParsePrinterAddr(t *testing.T) {
	cases := []struct {
		in   string
		port string
		ip   string
	}{
		{"192.168.1.254:8080", "8080", "192.168.1.254"},
		{"http://192.168.1.254/", "8080", "192.168.1.254"},
		{"http://192.168.1.254:9000", "9000", "192.168.1.254"},
		{"auto", "8080", ""},
	}
	for _, c := range cases {
		port, ip := parsePrinterAddr(c.in)
		gotIP := ""
		if ip != nil {
			gotIP = ip.String()
		}
		if port != c.port || gotIP != c.ip {
			t.Errorf("parsePrinterAddr(%q) = (%q,%q), want (%q,%q)", c.in, port, gotIP, c.port, c.ip)
		}
	}
}

func TestIsDialError(t *testing.T) {
	opErr := &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	if !isDialError(opErr) {
		t.Fatal("expected dial error")
	}
	if isDialError(errors.New("printer returned HTTP 500")) {
		t.Fatal("HTTP error must not count as dial error")
	}
}
