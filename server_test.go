package main

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOctoPrintUploadPipeline(t *testing.T) {
	var receivedName string
	var receivedBody string

	fakePrinter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"IDLE"}`))
		case "/api/v1/upload":
			if err := r.ParseMultipartForm(10 << 20); err != nil {
				t.Fatalf("printer parse multipart: %v", err)
			}
			f, h, err := r.FormFile("file")
			if err != nil {
				t.Fatalf("printer form file: %v", err)
			}
			defer f.Close()
			b, _ := io.ReadAll(f)
			receivedName = h.Filename
			receivedBody = string(b)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("Upload successfully"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakePrinter.Close()

	ivi := NewIVIClient(fakePrinter.URL, false, false, "")
	bridge := NewBridgeServer(ivi, "", true, true, "")
	bridge.Now = func() time.Time { return time.Date(2026, 11, 21, 18, 5, 6, 0, time.UTC) }
	ts := httptest.NewServer(bridge.Handler())
	defer ts.Close()

	// 1. Version handshake
	resp, err := http.Get(ts.URL + "/api/version")
	if err != nil {
		t.Fatalf("GET /api/version: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}

	// 2. Upload OrcaSlicer G-code via /api/files/local
	sampleGCode := "; HEADER_BLOCK_START\nM82 ;absolute extrusion mode\n;Header Start\n;material_type: PLA\n;nozzle_temperature(°C): 220\n;build_plate_temperature(°C): 60\n;Header End\n;Start GCode begin\nM104 S220\n;Start GCode end\nG1 X10 Y20 Z0.2\n"

	uploadOnce := func(filename string) (int, map[string]any) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		fw, _ := mw.CreateFormFile("file", filename)
		_, _ = fw.Write([]byte(sampleGCode))
		_ = mw.WriteField("print", "false")
		_ = mw.Close()

		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/files/local", &buf)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /api/files/local: %v", err)
		}
		defer r.Body.Close()
		var doc map[string]any
		_ = json.NewDecoder(r.Body).Decode(&doc)
		return r.StatusCode, doc
	}

	code, _ := uploadOnce("benchy.gcode")
	if code != http.StatusOK {
		t.Fatalf("first upload expected 200, got %d", code)
	}
	if receivedName != "benchy.gcode" {
		t.Fatalf("expected benchy.gcode, got %q", receivedName)
	}
	if !strings.HasPrefix(receivedBody, ";Header Start\n") {
		t.Fatalf("expected transformed G-code starting with ;Header Start, got:\n%s", receivedBody)
	}

	// 3. Second upload with same filename should be auto-renamed for IVI safety
	code2, _ := uploadOnce("benchy.gcode")
	if code2 != http.StatusOK {
		t.Fatalf("second upload expected 200, got %d", code2)
	}
	if receivedName != "benchy_180506.gcode" {
		t.Fatalf("expected duplicate to be renamed to benchy_180506.gcode, got %q", receivedName)
	}
}

func TestUploadAndPrintUSBSerial(t *testing.T) {
	fakePrinter := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/status":
			_, _ = w.Write([]byte(`{"status":"IDLE"}`))
		case "/api/v1/upload":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("Upload successfully"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakePrinter.Close()

	ivi := NewIVIClient(fakePrinter.URL, false, false, "")
	bridge := NewBridgeServer(ivi, "", true, true, "")
	bridge.Serial = NewSerialController("auto", 115200, true) // dry-run USB serial
	defer bridge.Serial.Close()
	// Give dry-run serial loop a moment to mark Connected=true.
	deadline := time.Now().Add(2 * time.Second)
	for !bridge.Serial.Snapshot().Connected && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	ts := httptest.NewServer(bridge.Handler())
	defer ts.Close()

	sampleGCode := "; HEADER_BLOCK_START\nM82 ;absolute extrusion mode\n;Header Start\n;material_type: PLA\n;nozzle_temperature(°C): 220\n;build_plate_temperature(°C): 60\n;Header End\n;Start GCode begin\nG28\nG1 E7.0 F300\n;Start GCode end\nG1 X10 Y20 Z0.2\n"

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "gear.gcode")
	_, _ = fw.Write([]byte(sampleGCode))
	_ = mw.WriteField("print", "true")
	_ = mw.Close()

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/files/local", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST /api/files/local (print=true): %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("expected 200 for Upload & Print with USB serial, got %d: %s", resp.StatusCode, string(b))
	}

	// Wait for dry-run print to complete and verify PrintJobSnapshot recorded completion.
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pj := bridge.Serial.PrintJobSnapshot()
		if pj != nil && !pj.Active && pj.State == "Completed" {
			if pj.FileName != "gear.gcode" || pj.TotalLines < 3 || pj.SentLines != pj.TotalLines {
				t.Fatalf("unexpected completed print job status: %+v", pj)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for dry-run USB serial print to complete; status=%+v", bridge.Serial.PrintJobSnapshot())
}

func TestTouchscreenJobInference(t *testing.T) {
	if got := estimateDurationFromFilename("PGB-CARTRIDGE_PLA_7h42m.gcode"); got != 7*3600+42*60 {
		t.Fatalf("expected 7h42m = 27720s, got %v", got)
	}
	if got := estimateDurationFromFilename("part_PLA_25m37s_112108.gcode"); got != 25*60+37 {
		t.Fatalf("expected 25m37s = 1537s, got %v", got)
	}

	ivi := NewIVIClient("http://127.0.0.1:8080", true, false, "")
	bridge := NewBridgeServer(ivi, "", true, true, "")
	now := time.Date(2026, 11, 27, 12, 30, 0, 0, time.UTC)
	bridge.Now = func() time.Time { return now }
	bridge.recordUpload(UploadRecord{
		Timestamp: now.Add(-3*time.Hour - 25*time.Minute),
		SentName:  "PGB-CARTRIDGE_PLA_7h42m.gcode",
		Meta:      GCodeMeta{TotalLines: 500000, MaxZ: 10.25, BedTemp: "60"},
	})

	ss := SerialState{
		Connected:     true,
		WorkingStatus: "WORKING_SCREEN",
		Z:             5.00,
		BedTarget:     60,
	}
	job := bridge.inferTouchscreenJob(ss)
	if job == nil || !job.Active || job.Source != "touchscreen" {
		t.Fatalf("expected active touchscreen job, got %+v", job)
	}
	if job.FileName != "PGB-CARTRIDGE_PLA_7h42m.gcode" {
		t.Fatalf("unexpected filename: %q", job.FileName)
	}
	if job.Completion < 40 || job.Completion > 55 {
		t.Fatalf("expected ~45-50%% completion, got %.1f%%", job.Completion)
	}
	if job.EstimatedLeftSec < 12000 || job.EstimatedLeftSec > 17000 {
		t.Fatalf("expected ~4h remaining (14400s), got %ds", job.EstimatedLeftSec)
	}

	// An older file uploaded 8h ago that just started printing (Z=0.8 / 10.0 mm)
	// must NOT treat the 8h-old upload timestamp as the print start time.
	bridge.recordUpload(UploadRecord{
		Timestamp:   now.Add(-8 * time.Hour),
		SentName:    "ACT-MOTOR-PLATE_PLA_7h43m.gcode",
		PrintStatus: "printing",
		Meta:        GCodeMeta{TotalLines: 375975, MaxZ: 10.0, BedTemp: "60", EstTimeSec: 27756},
	})
	job2 := bridge.inferTouchscreenJob(SerialState{
		Connected:     true,
		WorkingStatus: "WORKING_SCREEN",
		Z:             0.8,
		BedTarget:     60,
	})
	if job2 == nil || job2.FileName != "ACT-MOTOR-PLATE_PLA_7h43m.gcode" {
		t.Fatalf("expected ACT-MOTOR-PLATE, got %+v", job2)
	}
	if job2.Completion < 7.0 || job2.Completion > 9.0 {
		t.Fatalf("expected ~8%% completion from Z height (not 67%% from stale upload time), got %.1f%%", job2.Completion)
	}

	// With ZProfile + live within-layer E interpolation, a tapered part reports
	// exact non-linear completion and self-calibrated ETA.
	bridge.recordUpload(UploadRecord{
		Timestamp:   now.Add(-4 * time.Hour),
		SentName:    "ACT-OUTPUT-COVER_PLA_6h32m.gcode",
		PrintStatus: "printing",
		Meta: GCodeMeta{
			TotalLines: 300000,
			MaxZ:       10.0,
			PrintMaxZ:  8.0,
			BedTemp:    "60",
			EstTimeSec: 23500,
			ZProfile: []ZLayerProgress{
				{Z: 0.2, LinePct: 0, ExtPct: 0, LayerE: 50},
				{Z: 4.0, LinePct: 55, ExtPct: 55, LayerE: 40},
				{Z: 7.4, LinePct: 92, ExtPct: 92, LayerE: 20},
				{Z: 8.0, LinePct: 98, ExtPct: 98, LayerE: 10},
			},
		},
	})
	job3 := bridge.inferTouchscreenJob(SerialState{
		Connected:     true,
		WorkingStatus: "WORKING_SCREEN",
		Z:             7.4,
		ScreenLayerE:  10.0, // halfway through Z=7.4 layer -> ~95%
		BedTarget:     60,
	})
	if job3 == nil || job3.Completion < 94.0 || job3.Completion > 96.5 {
		t.Fatalf("expected ~95%% completion from ZProfile+E, got %+v", job3)
	}
	if job3.MaxZ != 8.0 {
		t.Fatalf("expected PrintMaxZ=8.0, got %.2f", job3.MaxZ)
	}

	// Regression: on a freshly observed IDLE -> WORKING_SCREEN start, high Z
	// approach moves (e.g. Z=15mm descending from home Z=234mm before hitting
	// the bed) must report ~0% rather than 99.5%.
	bridge.Serial = NewSerialController("off", 115200, true)
	bridge.Serial.mu.Lock()
	bridge.Serial.screenPrintStartedAt = now.Add(-15 * time.Second)
	bridge.Serial.screenPrintObserved = true
	bridge.Serial.screenReachedBed = false
	bridge.Serial.mu.Unlock()
	jobStart := bridge.inferTouchscreenJob(SerialState{
		Connected:     true,
		WorkingStatus: "WORKING_SCREEN",
		Z:             15.0,
		ScreenAtBed:   false,
		BedTarget:     60,
	})
	if jobStart == nil || jobStart.Completion > 2.0 {
		t.Fatalf("expected ~0%% during startup Z-approach (not 99%%), got %+v", jobStart)
	}
}

func TestHistoryPrintedAndRemove(t *testing.T) {
	statePath := t.TempDir() + "/history.json"
	ivi := NewIVIClient("http://127.0.0.1:8080", true, false, "")
	bridge := NewBridgeServer(ivi, "", true, true, statePath)
	t1 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 11, 28, 13, 0, 0, 0, time.UTC)
	bridge.recordUpload(UploadRecord{Timestamp: t1, SentName: "part_a.gcode", SizeBytes: 100})
	bridge.recordUpload(UploadRecord{Timestamp: t2, SentName: "part_b.gcode", SizeBytes: 200})

	ts := httptest.NewServer(bridge.Handler())
	defer ts.Close()

	// 1. First tap cycles part_a: "" -> "printing" (and pins it as active touchscreen job).
	resp, err := http.Post(ts.URL+"/api/ivi/history/printed", "application/json",
		strings.NewReader(`{"sent_name":"part_a.gcode","timestamp":"`+t1.Format(time.RFC3339Nano)+`"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ivi/history/printed (1st tap) failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()
	if hist := bridge.getHistory(); hist[1].PrintStatus != "printing" || hist[1].Printed {
		t.Fatalf("expected part_a print_status=printing, got %+v", hist[1])
	}

	// 2. Second tap cycles part_a: "printing" -> "printed".
	resp, err = http.Post(ts.URL+"/api/ivi/history/printed", "application/json",
		strings.NewReader(`{"sent_name":"part_a.gcode","timestamp":"`+t1.Format(time.RFC3339Nano)+`"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ivi/history/printed (2nd tap) failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 3. Reload from StateFile and verify printed=true persisted.
	reloaded := NewBridgeServer(ivi, "", true, true, statePath)
	hist := reloaded.getHistory()
	if len(hist) != 2 || !hist[1].Printed || hist[1].PrintStatus != "printed" || hist[0].Printed {
		t.Fatalf("expected part_a printed=true and part_b printed=false, got %+v", hist)
	}

	// 3. Remove part_b from history.
	resp, err = http.Post(ts.URL+"/api/ivi/history/remove", "application/json",
		strings.NewReader(`{"sent_name":"part_b.gcode","timestamp":"`+t2.Format(time.RFC3339Nano)+`"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/ivi/history/remove failed: err=%v status=%v", err, resp)
	}
	resp.Body.Close()

	// 4. Verify part_b is gone from history, part_a remains printed, and seenNames still protects part_b.
	hist = bridge.getHistory()
	if len(hist) != 1 || hist[0].SentName != "part_a.gcode" || !hist[0].Printed {
		t.Fatalf("unexpected history after remove: %+v", hist)
	}
	if _, renamed := bridge.chooseFilename("part_b.gcode", t2.Add(time.Minute)); !renamed {
		t.Fatalf("expected removed filename part_b.gcode to still trigger unique-names protection")
	}
}
