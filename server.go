package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	octoVersionServer = "1.9.3"
	octoVersionText   = "OctoPrint 1.9.3"
	maxUploadBytes    = 256 << 20 // 256 MiB
	maxHistoryEntries = 100
)

type UploadRecord struct {
	Timestamp    time.Time `json:"timestamp"`
	OriginalName string    `json:"original_name"`
	SentName     string    `json:"sent_name"`
	Renamed      bool      `json:"renamed"`
	SizeBytes    int       `json:"size_bytes"`
	Meta         GCodeMeta `json:"meta"`
	Response     string    `json:"response"`
	Printed      bool      `json:"printed,omitempty"`
	PrintStatus  string    `json:"print_status,omitempty"` // "" | "printing" | "printed"
}

type BridgeServer struct {
	IVI           *IVIClient
	Serial        *SerialController
	APIKey        string
	AutoTransform bool
	UniqueNames   bool
	StateFile     string
	Now           func() time.Time

	mu               sync.Mutex
	history          []UploadRecord
	seenNames        map[string]bool
	pinnedScreenFile string
}

func NewBridgeServer(ivi *IVIClient, apiKey string, autoTransform, uniqueNames bool, stateFile string) *BridgeServer {
	s := &BridgeServer{
		IVI:           ivi,
		APIKey:        apiKey,
		AutoTransform: autoTransform,
		UniqueNames:   uniqueNames,
		StateFile:     stateFile,
		Now:           time.Now,
		seenNames:     make(map[string]bool),
	}
	s.loadState()
	return s
}

func (s *BridgeServer) loadState() {
	if s.StateFile == "" {
		return
	}
	data, err := os.ReadFile(s.StateFile)
	if err != nil {
		return
	}
	var records []UploadRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return
	}
	for i := range records {
		if records[i].PrintStatus == "" && records[i].Printed {
			records[i].PrintStatus = "printed"
		} else if records[i].PrintStatus == "printed" {
			records[i].Printed = true
		}
		s.seenNames[strings.ToLower(records[i].SentName)] = true
	}
	s.history = records
}

func (s *BridgeServer) saveStateLocked() {
	if s.StateFile == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(s.StateFile), 0o755); err != nil {
		return
	}
	data, err := json.MarshalIndent(s.history, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(s.StateFile, data, 0o644)
}

// chooseFilename sanitizes the filename for the IVI's kore HTTP server and
// appends a timestamp suffix if UniqueNames is enabled and the filename was
// already uploaded (mitigating the IVI's silent duplicate-filename quirk).
//
// The IVI firmware checks the file extension using the FIRST '.' in the
// filename (strchr instead of strrchr), so any extra '.' in the stem (such as
// "tol0.090") causes HTTP 412 "File type error". We replace interior dots in
// the stem with '_' so the only '.' precedes ".gcode".
func (s *BridgeServer) chooseFilename(orig string, now time.Time) (string, bool) {
	base := filepath.Base(strings.TrimSpace(orig))
	if base == "" || base == "." || base == "/" {
		base = "upload.gcode"
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	if strings.Contains(stem, ".") {
		stem = strings.ReplaceAll(stem, ".", "_")
		base = stem + ext
	}
	if !s.UniqueNames {
		return base, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.seenNames[strings.ToLower(base)] {
		return base, false
	}
	stamp := now.Format("150405")
	candidate := fmt.Sprintf("%s_%s%s", stem, stamp, ext)
	for i := 2; s.seenNames[strings.ToLower(candidate)]; i++ {
		candidate = fmt.Sprintf("%s_%s_%d%s", stem, stamp, i, ext)
	}
	return candidate, true
}

func (s *BridgeServer) recordUpload(rec UploadRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seenNames[strings.ToLower(rec.SentName)] = true
	s.history = append([]UploadRecord{rec}, s.history...)
	if len(s.history) > maxHistoryEntries {
		s.history = s.history[:maxHistoryEntries]
	}
	s.saveStateLocked()
}

func (s *BridgeServer) getHistory() []UploadRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make([]UploadRecord, len(s.history))
	copy(cp, s.history)
	return cp
}

func (s *BridgeServer) authOK(r *http.Request) bool {
	if s.APIKey == "" {
		return true
	}
	return r.Header.Get("X-Api-Key") == s.APIKey
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *BridgeServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/version", s.handleVersion)
	mux.HandleFunc("/api/files/local", s.handleFilesLocal)
	mux.HandleFunc("/api/files", s.handleFiles)
	mux.HandleFunc("/api/job", s.handleJob)
	mux.HandleFunc("/api/printer", s.handlePrinter)
	mux.HandleFunc("/api/connection", s.handleConnection)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/ivi/state", s.handleIVIState)
	mux.HandleFunc("/api/ivi/upload", s.handleIVIUpload)
	mux.HandleFunc("/api/ivi/settings", s.handleIVISettings)
	mux.HandleFunc("/api/ivi/command", s.handleIVICommand)
	mux.HandleFunc("/api/ivi/history/clear", s.handleIVIHistoryClear)
	mux.HandleFunc("/api/ivi/history/printed", s.handleIVIHistoryPrinted)
	mux.HandleFunc("/api/ivi/history/remove", s.handleIVIHistoryRemove)
	mux.HandleFunc("/api/ivi/screen_job", s.handleScreenJobPin)
	mux.HandleFunc("/api/ivi/serial/gcode", s.handleSerialGCode)
	mux.HandleFunc("/api/ivi/serial/jog", s.handleSerialJog)
	mux.HandleFunc("/api/ivi/serial/home", s.handleSerialHome)
	mux.HandleFunc("/api/ivi/serial/temp", s.handleSerialTemp)
	mux.HandleFunc("/api/ivi/serial/extrude", s.handleSerialExtrude)
	mux.HandleFunc("/api/ivi/serial/fan", s.handleSerialFan)
	mux.HandleFunc("/api/ivi/serial/babystep", s.handleSerialBabystep)
	mux.HandleFunc("/api/ivi/serial/motors_off", s.handleSerialMotorsOff)
	mux.HandleFunc("/api/ivi/serial/estop", s.handleSerialEStop)
	mux.HandleFunc("/api/ivi/serial/console/clear", s.handleSerialConsoleClear)
	return mux
}

func (s *BridgeServer) handleVersion(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"api":    "0.1",
		"server": octoVersionServer,
		"text":   octoVersionText,
	})
}

func (s *BridgeServer) handleFiles(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	// Expose recent bridge uploads so slicers see something useful.
	hist := s.getHistory()
	files := make([]map[string]any, 0, len(hist))
	for _, rec := range hist {
		files = append(files, map[string]any{
			"name":   rec.SentName,
			"path":   rec.SentName,
			"origin": "local",
			"size":   rec.SizeBytes,
			"date":   rec.Timestamp.Unix(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"files": files,
		"free":  0,
	})
}

func (s *BridgeServer) handleFilesLocal(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method == http.MethodGet {
		s.handleFiles(w, r)
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}

	rec, payload, wantPrint, err := s.processUploadRequest(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	if wantPrint {
		if s.Serial != nil && s.Serial.Snapshot().Enabled {
			if pErr := s.Serial.StartPrint(rec.SentName, payload); pErr != nil {
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":  "uploaded to printer, but USB serial print NOT started",
					"detail": pErr.Error(),
					"file":   rec.SentName,
					"hint":   "The transformed file is on the printer; ensure USB serial is connected and the printer is idle, or start it from the touchscreen.",
				})
				return
			}
		} else {
			code, detail, cmdErr := s.IVI.Command(r.Context(), "start_print", nil)
			if cmdErr != nil {
				if code == 0 {
					code = http.StatusConflict
				}
				writeJSON(w, code, map[string]any{
					"error":  "uploaded, but print NOT started",
					"detail": cmdErr.Error(),
					"raw":    detail,
					"file":   rec.SentName,
					"hint":   "The transformed file is on the printer; connect USB serial (--serial auto) for Upload and Print, or start it from the printer's Files screen.",
				})
				return
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"done": true,
		"files": map[string]any{
			"local": map[string]any{
				"name":   rec.SentName,
				"path":   rec.SentName,
				"origin": "local",
				"refs": map[string]string{
					"resource": "file",
					"download": "/downloads/files/local/" + rec.SentName,
				},
			},
		},
	})
}

func (s *BridgeServer) processUploadRequest(r *http.Request) (UploadRecord, []byte, bool, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		return UploadRecord{}, nil, false, fmt.Errorf("parse multipart form: %w", err)
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		return UploadRecord{}, nil, false, fmt.Errorf("missing 'file' field: %w", err)
	}
	defer file.Close()

	raw, err := io.ReadAll(file)
	if err != nil {
		return UploadRecord{}, nil, false, fmt.Errorf("read upload: %w", err)
	}
	wantPrint := strings.EqualFold(strings.TrimSpace(r.FormValue("print")), "true")

	now := s.Now()
	payload := raw
	var meta GCodeMeta
	if s.AutoTransform {
		transformed, m, tErr := TransformGCode(raw, now)
		if tErr != nil {
			return UploadRecord{}, nil, wantPrint, fmt.Errorf("transform gcode: %w", tErr)
		}
		payload = transformed
		meta = m
	}

	origName := header.Filename
	if origName == "" {
		origName = "upload.gcode"
	}
	sentName, renamed := s.chooseFilename(origName, now)

	respText, err := s.IVI.Upload(r.Context(), sentName, payload)
	if err != nil {
		return UploadRecord{}, nil, wantPrint, err
	}

	rec := UploadRecord{
		Timestamp:    now,
		OriginalName: origName,
		SentName:     sentName,
		Renamed:      renamed,
		SizeBytes:    len(payload),
		Meta:         meta,
		Response:     respText,
	}
	s.recordUpload(rec)
	log.Printf("[bridge] uploaded %q as %q (transformed=%v, lines=%d/%d, nozzle=%sC, bed=%sC)",
		origName, sentName, meta.Transformed, meta.TotalLines, meta.ValidLines, meta.NozzleTemp, meta.BedTemp)
	for _, warn := range meta.Warnings {
		log.Printf("[bridge] WARNING (%s): %s", sentName, warn)
	}
	return rec, payload, wantPrint, nil
}

func (s *BridgeServer) handleJob(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method == http.MethodGet {
		st := s.IVI.Status(r.Context())
		stateText := st.OctoState
		lastFile := ""
		hist := s.getHistory()
		if len(hist) > 0 {
			lastFile = hist[0].SentName
		}
		var completion any
		var printTime any
		var printTimeLeft any
		if pj := s.Serial.PrintJobSnapshot(); pj != nil && pj.Active {
			stateText = pj.State
			lastFile = pj.FileName
			completion = pj.Completion
			printTime = pj.ElapsedSec
			if pj.EstimatedLeftSec > 0 {
				printTimeLeft = pj.EstimatedLeftSec
			}
		} else if s.Serial != nil {
			ss := s.Serial.Snapshot()
			if sj := s.inferTouchscreenJob(ss); sj != nil {
				stateText = sj.State
				lastFile = sj.FileName
				completion = sj.Completion
				printTime = sj.ElapsedSec
				if sj.EstimatedLeftSec > 0 {
					printTimeLeft = sj.EstimatedLeftSec
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"state": stateText,
			"job": map[string]any{
				"file": map[string]any{
					"name":   lastFile,
					"origin": "local",
				},
			},
			"progress": map[string]any{
				"completion":    completion,
				"printTime":     printTime,
				"printTimeLeft": printTimeLeft,
			},
		})
		return
	}
	if r.Method == http.MethodPost {
		var body struct {
			Command string `json:"command"`
			Action  string `json:"action"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
			return
		}
		// Route active USB-serial print controls directly to SerialController.
		if s.Serial != nil && s.Serial.IsPrinting() {
			var err error
			switch body.Command {
			case "cancel":
				err = s.Serial.CancelPrint()
			case "pause":
				switch strings.ToLower(strings.TrimSpace(body.Action)) {
				case "resume":
					err = s.Serial.ResumePrint()
				case "toggle":
					if pj := s.Serial.PrintJobSnapshot(); pj != nil && pj.State == "Paused" {
						err = s.Serial.ResumePrint()
					} else {
						err = s.Serial.PausePrint()
					}
				default:
					err = s.Serial.PausePrint()
				}
			case "resume":
				err = s.Serial.ResumePrint()
			default:
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported command: " + body.Command})
				return
			}
			if err != nil {
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mapping := map[string]string{
			"start":  "start_print",
			"cancel": "stop_print",
			"pause":  "pause_print",
			"resume": "resume_print",
		}
		ep, ok := mapping[body.Command]
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported command: " + body.Command})
			return
		}
		code, _, err := s.IVI.Command(r.Context(), ep, nil)
		if err != nil {
			if code == 0 {
				code = http.StatusConflict
			}
			writeJSON(w, code, map[string]string{"error": err.Error()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
}

func (s *BridgeServer) handlePrinter(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	st := s.IVI.Status(r.Context())
	stateText := st.OctoState
	nozzleActual, nozzleTarget := 0.0, 0.0
	bedActual, bedTarget := 0.0, 0.0
	if s.Serial != nil {
		ss := s.Serial.Snapshot()
		if ss.Connected {
			nozzleActual, nozzleTarget = ss.NozzleActual, ss.NozzleTarget
			bedActual, bedTarget = ss.BedActual, ss.BedTarget
			if ss.PrintJob != nil && ss.PrintJob.Active {
				stateText = ss.PrintJob.State
			} else if ss.WorkingStatus != "" && ss.WorkingStatus != "IDLE" {
				stateText = "Printing"
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"state": map[string]any{
			"text": stateText,
			"flags": map[string]bool{
				"operational":   st.Reachable,
				"printing":      stateText == "Printing",
				"paused":        stateText == "Paused",
				"ready":         stateText == "Operational",
				"error":         !st.Reachable,
				"closedOrError": !st.Reachable,
			},
		},
		"temperature": map[string]any{
			"tool0": map[string]float64{"actual": nozzleActual, "target": nozzleTarget},
			"bed":   map[string]float64{"actual": bedActual, "target": bedTarget},
		},
	})
}

func (s *BridgeServer) handleConnection(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method == http.MethodPost {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	st := s.IVI.Status(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"current": map[string]any{
			"state":          st.OctoState,
			"port":           s.IVI.BaseURL,
			"baudrate":       nil,
			"printerProfile": "_default",
		},
		"options": map[string]any{
			"ports":     []string{s.IVI.BaseURL},
			"baudrates": []int{},
		},
	})
}

func (s *BridgeServer) handleSettings(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"appearance": map[string]string{"name": "IVI 3D Bridge"},
		"feature":    map[string]bool{},
	})
}

func (s *BridgeServer) handleIVIState(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	st := s.IVI.Status(ctx)
	s.mu.Lock()
	autoTransform := s.AutoTransform
	uniqueNames := s.UniqueNames
	s.mu.Unlock()
	var serialSnap SerialState
	if s.Serial != nil {
		serialSnap = s.Serial.Snapshot()
		if serialSnap.PrintJob == nil || !serialSnap.PrintJob.Active {
			if sj := s.inferTouchscreenJob(serialSnap); sj != nil {
				serialSnap.PrintJob = sj
			}
		}
	} else {
		serialSnap.Console = []ConsoleLine{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"printer_url":    s.IVI.BaseURL,
		"dry_run":        s.IVI.DryRun,
		"auto_transform": autoTransform,
		"unique_names":   uniqueNames,
		"allow_start":    s.IVI.AllowStart,
		"status":         st,
		"serial":         serialSnap,
		"history":        s.getHistory(),
	})
}

func (s *BridgeServer) handleIVISettings(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		AutoTransform *bool `json:"auto_transform"`
		UniqueNames   *bool `json:"unique_names"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
		return
	}
	s.mu.Lock()
	if body.AutoTransform != nil {
		s.AutoTransform = *body.AutoTransform
	}
	if body.UniqueNames != nil {
		s.UniqueNames = *body.UniqueNames
	}
	autoTransform := s.AutoTransform
	uniqueNames := s.UniqueNames
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{
		"auto_transform": autoTransform,
		"unique_names":   uniqueNames,
	})
}

func (s *BridgeServer) handleIVICommand(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
		Code     string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
		return
	}
	allowed := map[string]bool{
		"start_print":  true,
		"pause_print":  true,
		"resume_print": true,
		"stop_print":   true,
		"execute_code": true,
	}
	if !allowed[body.Endpoint] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported endpoint: " + body.Endpoint})
		return
	}
	var extra map[string][]string
	if body.Endpoint == "execute_code" {
		code := strings.TrimSpace(body.Code)
		if code == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing 'code' for execute_code"})
			return
		}
		extra = map[string][]string{"code": {code}}
	}
	code, raw, err := s.IVI.Command(r.Context(), body.Endpoint, extra)
	if err != nil {
		if code == 0 {
			code = http.StatusConflict
		}
		writeJSON(w, code, map[string]any{"error": err.Error(), "raw": raw})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "endpoint": body.Endpoint, "raw": raw})
}

func (s *BridgeServer) handleIVIHistoryClear(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	s.mu.Lock()
	s.history = nil
	s.seenNames = make(map[string]bool)
	s.saveStateLocked()
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func matchHistoryRecord(rec UploadRecord, sentName, timestamp string) bool {
	if rec.SentName != sentName {
		return false
	}
	ts := strings.TrimSpace(timestamp)
	if ts == "" {
		return true
	}
	if rec.Timestamp.Format(time.RFC3339Nano) == ts || rec.Timestamp.Format(time.RFC3339) == ts {
		return true
	}
	if parsed, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		return rec.Timestamp.Equal(parsed)
	}
	return false
}

func (s *BridgeServer) promotePrintingToPrinted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for i := range s.history {
		if s.history[i].PrintStatus == "printing" {
			s.history[i].PrintStatus = "printed"
			s.history[i].Printed = true
			log.Printf("[bridge] touchscreen print finished -> auto-marked printed: %q", s.history[i].SentName)
			changed = true
		}
	}
	s.pinnedScreenFile = ""
	if changed {
		s.saveStateLocked()
	}
}

func (s *BridgeServer) handleIVIHistoryPrinted(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		SentName  string  `json:"sent_name"`
		Timestamp string  `json:"timestamp"`
		Printed   *bool   `json:"printed"`
		Status    *string `json:"status"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
		return
	}
	if strings.TrimSpace(body.SentName) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing sent_name"})
		return
	}
	s.mu.Lock()
	idx := -1
	for i, rec := range s.history {
		if matchHistoryRecord(rec, body.SentName, body.Timestamp) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "history entry not found"})
		return
	}
	cur := s.history[idx].PrintStatus
	if cur == "" && s.history[idx].Printed {
		cur = "printed"
	}
	var next string
	if body.Status != nil {
		switch strings.ToLower(strings.TrimSpace(*body.Status)) {
		case "printing":
			next = "printing"
		case "printed":
			next = "printed"
		default:
			next = ""
		}
	} else if body.Printed != nil {
		if *body.Printed {
			next = "printed"
		} else {
			next = ""
		}
	} else {
		// 3-state cycle: "" (unprinted) -> "printing" -> "printed" -> ""
		switch cur {
		case "":
			next = "printing"
		case "printing":
			next = "printed"
		default:
			next = ""
		}
	}
	if next == "printing" {
		// Only one file can be actively printing at a time; also pin it as
		// the active touchscreen job so all dashboards track its exact ETA.
		for i := range s.history {
			if i != idx && s.history[i].PrintStatus == "printing" {
				s.history[i].PrintStatus = ""
			}
		}
		s.pinnedScreenFile = s.history[idx].SentName
	} else if s.pinnedScreenFile == s.history[idx].SentName {
		s.pinnedScreenFile = ""
	}
	s.history[idx].PrintStatus = next
	s.history[idx].Printed = (next == "printed")
	s.saveStateLocked()
	cp := make([]UploadRecord, len(s.history))
	copy(cp, s.history)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"print_status": next,
		"printed":      next == "printed",
		"history":      cp,
	})
}

func (s *BridgeServer) handleIVIHistoryRemove(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		SentName  string `json:"sent_name"`
		Timestamp string `json:"timestamp"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
		return
	}
	if strings.TrimSpace(body.SentName) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing sent_name"})
		return
	}
	s.mu.Lock()
	idx := -1
	for i, rec := range s.history {
		if matchHistoryRecord(rec, body.SentName, body.Timestamp) {
			idx = i
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "history entry not found"})
		return
	}
	// Remove from visible history without touching seenNames (preserving
	// duplicate-filename protection) or bridge logs.
	s.history = append(s.history[:idx], s.history[idx+1:]...)
	s.saveStateLocked()
	cp := make([]UploadRecord, len(s.history))
	copy(cp, s.history)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "history": cp})
}

func (s *BridgeServer) handleIVIUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	rec, _, _, err := s.processUploadRequest(r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *BridgeServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = io.WriteString(w, dashboardHTML)
}

