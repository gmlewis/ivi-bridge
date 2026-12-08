package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var iviStateToOcto = map[string]string{
	"IDLE":      "Operational",
	"PRINTING":  "Printing",
	"RUNNING":   "Printing",
	"PAUSED":    "Paused",
	"PAUSE":     "Paused",
	"FINISHED":  "Operational",
	"COMPLETED": "Operational",
	"BUSY":      "Printing",
}

// IVIClient talks to the IVI printer's embedded kore HTTP server on port 8080.
//
// The printer's address is not fixed: it is assigned by DHCP, so after a power
// cycle it may move. BaseURL therefore starts from --printer/IVI_PRINTER but
// is replaced automatically when a request fails at the transport level and
// discovery finds the IVI elsewhere on the LAN.
type IVIClient struct {
	DryRun     bool
	AllowStart bool

	statusHTTP *http.Client
	uploadHTTP *http.Client

	mu      sync.Mutex
	baseURL string
	token   string

	discoveryEnabled atomic.Bool
	discoverFn       func(context.Context, string) (string, error)

	discoverMu    sync.Mutex
	discovering   bool
	discoveryDone chan struct{}
	lastDiscover  time.Time
	lastBgScan    time.Time
}

func NewIVIClient(host string, dryRun, allowStart bool, token string) *IVIClient {
	c := &IVIClient{
		DryRun:     dryRun,
		AllowStart: allowStart,
		token:      token,
		statusHTTP: &http.Client{Timeout: 4 * time.Second, Transport: newPrinterTransport(3 * time.Second)},
		uploadHTTP: &http.Client{Timeout: 5 * time.Minute, Transport: newPrinterTransport(5 * time.Second)},
		discoverFn: discoverPrinter,
	}
	c.discoveryEnabled.Store(!dryRun)
	c.SetHost(host)
	return c
}

// newPrinterTransport keeps dial failures quick (so rediscovery is not stuck
// behind a 30s OS default) while still allowing slow large uploads.
func newPrinterTransport(dialTimeout time.Duration) *http.Transport {
	return &http.Transport{
		DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
		MaxIdleConns:          10,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// printerBaseURL normalizes a configured printer address. "auto" and "" mean
// "no address yet" (discovery decides).
func printerBaseURL(host string) string {
	h := strings.TrimSpace(host)
	if h == "" || strings.EqualFold(h, "auto") {
		return ""
	}
	if !strings.HasPrefix(h, "http://") && !strings.HasPrefix(h, "https://") {
		h = "http://" + h
	}
	return strings.TrimRight(h, "/")
}

// URL returns the printer base URL currently in use ("" until discovered).
func (c *IVIClient) URL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.baseURL
}

// SetHost retargets the client, e.g. after discovery finds a new address.
func (c *IVIClient) SetHost(host string) {
	c.mu.Lock()
	c.baseURL = printerBaseURL(host)
	c.mu.Unlock()
}

// SetDiscoveryEnabled controls automatic LAN rediscovery. Disabled in dry-run.
func (c *IVIClient) SetDiscoveryEnabled(v bool) {
	c.discoveryEnabled.Store(v && !c.DryRun)
}

// TriggerDiscovery starts a background LAN scan if one is not already running
// and the last scan was not just moments ago. It never blocks.
func (c *IVIClient) TriggerDiscovery() {
	c.triggerDiscovery("", false)
}

// triggerDiscovery is TriggerDiscovery with a hint (the address that failed)
// and a flag for status-poll-triggered scans, which are rate-limited more
// aggressively so an offline printer doesn't cause a constant /24 sweep.
func (c *IVIClient) triggerDiscovery(hint string, background bool) {
	if !c.discoveryEnabled.Load() {
		return
	}
	done, started := c.startDiscovery(background)
	if !started {
		return
	}
	go func() {
		defer c.finishDiscovery(done)
		ctx, cancel := context.WithTimeout(context.Background(), discoveryTimeout)
		defer cancel()
		c.runDiscovery(ctx, hint)
	}()
}

// startDiscovery coordinates concurrent callers so only one scan runs at a
// time. When a scan is already running its completion channel is returned;
// when the last scan was too recent no scan is started and done is nil.
func (c *IVIClient) startDiscovery(background bool) (done chan struct{}, started bool) {
	c.discoverMu.Lock()
	defer c.discoverMu.Unlock()
	if c.discovering {
		return c.discoveryDone, false
	}
	now := time.Now()
	if background {
		if now.Sub(c.lastBgScan) < backgroundMinScan {
			return nil, false
		}
	} else if now.Sub(c.lastDiscover) < discoverMinTries {
		return nil, false
	}
	c.discovering = true
	c.lastDiscover = now
	if background {
		c.lastBgScan = now
	}
	c.discoveryDone = make(chan struct{})
	return c.discoveryDone, true
}

func (c *IVIClient) finishDiscovery(done chan struct{}) {
	c.discoverMu.Lock()
	c.discovering = false
	c.discoveryDone = nil
	close(done)
	c.discoverMu.Unlock()
}

func (c *IVIClient) runDiscovery(ctx context.Context, hint string) {
	host, err := c.discoverFn(ctx, hint)
	if err != nil {
		log.Printf("[discover] IVI printer not found: %v", err)
		return
	}
	old := c.URL()
	c.SetHost(host)
	if nu := c.URL(); nu != old {
		if old == "" {
			log.Printf("[discover] IVI printer is at %s", nu)
		} else {
			log.Printf("[discover] IVI printer moved: %s -> %s", old, nu)
		}
	} else {
		log.Printf("[discover] IVI printer confirmed at %s", nu)
	}
}

// ensureDiscovered waits for (or performs) a LAN scan and returns the address
// to use. hint is the address that just failed, used to choose the subnet.
func (c *IVIClient) ensureDiscovered(ctx context.Context, hint string) (string, error) {
	if !c.discoveryEnabled.Load() {
		return "", fmt.Errorf("printer address is unknown and discovery is disabled")
	}
	done, started := c.startDiscovery(false)
	if started {
		// Run the scan detached from the caller's request context: if the
		// client disconnects, the scan still completes and the next request
		// finds the printer at its new address.
		go func() {
			defer c.finishDiscovery(done)
			scanCtx, cancel := context.WithTimeout(context.Background(), discoveryTimeout)
			defer cancel()
			c.runDiscovery(scanCtx, hint)
		}()
	}
	if done != nil {
		select {
		case <-done:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if u := c.URL(); u != "" {
		return u, nil
	}
	return "", fmt.Errorf("IVI printer not found on the local network")
}

// currentURL returns the address to use, discovering one if necessary.
func (c *IVIClient) currentURL(ctx context.Context) (string, error) {
	if u := c.URL(); u != "" {
		return u, nil
	}
	return c.ensureDiscovered(ctx, "")
}

// isDialError reports whether err means the printer could not be reached at
// all (refused, unreachable, no route, dial timeout) rather than being an HTTP
// or application-level failure. Only dial failures are worth a rediscovery.
func isDialError(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Op == "dial"
	}
	return false
}

type PrinterStatus struct {
	Reachable bool   `json:"reachable"`
	RawState  string `json:"raw_state"`
	OctoState string `json:"octo_state"`
	Error     string `json:"error,omitempty"`
}

func offlineStatus(err error) PrinterStatus {
	return PrinterStatus{Reachable: false, OctoState: "Offline", Error: err.Error()}
}

func (c *IVIClient) Status(ctx context.Context) PrinterStatus {
	if c.DryRun {
		return PrinterStatus{
			Reachable: true,
			RawState:  "IDLE",
			OctoState: "Operational",
		}
	}
	base, err := c.currentURL(ctx)
	if err != nil {
		return offlineStatus(err)
	}
	st, err := c.statusOnce(ctx, base)
	if err != nil {
		// Status polling must stay fast: kick a scan in the background and
		// report Offline this once. The next poll will use the new address.
		if isDialError(err) {
			c.triggerDiscovery(base, true)
		}
		return st
	}
	return st
}

func (c *IVIClient) statusOnce(ctx context.Context, base string) (PrinterStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/status", nil)
	if err != nil {
		return offlineStatus(err), err
	}
	resp, err := c.statusHTTP.Do(req)
	if err != nil {
		return offlineStatus(err), err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var doc struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(body, &doc)
	raw := strings.ToUpper(strings.TrimSpace(doc.Status))
	if raw == "" {
		raw = "IDLE"
	}
	octo, ok := iviStateToOcto[raw]
	if !ok {
		octo = "Operational"
	}
	return PrinterStatus{
		Reachable: true,
		RawState:  raw,
		OctoState: octo,
	}, nil
}

// Upload sends raw G-code bytes to POST /api/v1/upload (unauthenticated on IVI).
func (c *IVIClient) Upload(ctx context.Context, filename string, data []byte) (string, error) {
	if c.DryRun {
		log.Printf("[ivi] DRY-RUN upload %q (%d bytes)", filename, len(data))
		return "Upload successfully (dry-run)", nil
	}

	body, contentType, err := c.buildUploadBody(filename, data)
	if err != nil {
		return "", err
	}

	base, err := c.currentURL(ctx)
	if err != nil {
		return "", err
	}
	text, err := c.uploadOnce(ctx, base, filename, len(data), body, contentType)
	if err != nil && isDialError(err) && c.discoveryEnabled.Load() {
		if newBase, derr := c.ensureDiscovered(ctx, base); derr == nil && newBase != base {
			text, err = c.uploadOnce(ctx, newBase, filename, len(data), body, contentType)
		}
	}
	return text, err
}

func (c *IVIClient) buildUploadBody(filename string, data []byte) ([]byte, string, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	c.mu.Lock()
	tok := c.token
	c.mu.Unlock()
	if tok != "" {
		_ = mw.WriteField("token", tok)
	}

	// Preserve filename verbatim (spaces and parentheses work on IVI).
	safeName := strings.ReplaceAll(filename, `"`, `_`)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename="%s"`, safeName))
	h.Set("Content-Type", "application/octet-stream")
	fw, err := mw.CreatePart(h)
	if err != nil {
		return nil, "", fmt.Errorf("create multipart part: %w", err)
	}
	if _, err := fw.Write(data); err != nil {
		return nil, "", fmt.Errorf("write multipart payload: %w", err)
	}
	if err := mw.Close(); err != nil {
		return nil, "", fmt.Errorf("close multipart writer: %w", err)
	}
	return buf.Bytes(), mw.FormDataContentType(), nil
}

func (c *IVIClient) uploadOnce(ctx context.Context, base, filename string, dataLen int, body []byte, contentType string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/upload", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := c.uploadHTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("POST /api/v1/upload: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(respBody))
	log.Printf("[ivi] upload %q (%d bytes) -> HTTP %d %q", filename, dataLen, resp.StatusCode, text)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return text, fmt.Errorf("printer returned HTTP %d: %s", resp.StatusCode, text)
	}
	low := strings.ToLower(text)
	if !strings.Contains(low, "success") && !strings.Contains(low, "complete") {
		return text, fmt.Errorf("unexpected upload response (HTTP %d): %s", resp.StatusCode, text)
	}
	return text, nil
}

// Command forwards a control command (start_print, pause_print, resume_print,
// stop_print, execute_code) when AllowStart is enabled.
func (c *IVIClient) Command(ctx context.Context, endpoint string, extra url.Values) (int, string, error) {
	if !c.AllowStart {
		return http.StatusConflict, "", fmt.Errorf(
			"%s disabled by default (IVI /api/v1/status reports IDLE mid-print; start from the printer's Files screen or restart bridge with --allow-start)",
			endpoint,
		)
	}
	if c.DryRun {
		log.Printf("[ivi] DRY-RUN command /api/v1/%s %v", endpoint, extra)
		return http.StatusOK, "dry-run", nil
	}

	form := url.Values{}
	for k, vals := range extra {
		for _, v := range vals {
			form.Add(k, v)
		}
	}
	c.mu.Lock()
	tok := c.token
	c.mu.Unlock()
	if tok != "" && form.Get("token") == "" {
		form.Set("token", tok)
	}
	payload := []byte(form.Encode())

	base, err := c.currentURL(ctx)
	if err != nil {
		return 0, "", err
	}
	code, text, err := c.commandOnce(ctx, base, endpoint, payload)
	if err != nil && isDialError(err) && c.discoveryEnabled.Load() {
		if newBase, derr := c.ensureDiscovered(ctx, base); derr == nil && newBase != base {
			code, text, err = c.commandOnce(ctx, newBase, endpoint, payload)
		}
	}
	return code, text, err
}

func (c *IVIClient) commandOnce(ctx context.Context, base, endpoint string, payload []byte) (int, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/"+endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := c.statusHTTP.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	text := strings.TrimSpace(string(body))
	log.Printf("[ivi] command /api/v1/%s -> HTTP %d %q", endpoint, resp.StatusCode, text)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, text, fmt.Errorf("printer returned HTTP %d: %s", resp.StatusCode, text)
	}
	return resp.StatusCode, text, nil
}
