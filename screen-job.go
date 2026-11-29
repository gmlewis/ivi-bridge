package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reFilenameDuration = regexp.MustCompile(`_(?:(\d+)d)?(?:(\d+)h)?(?:(\d+)m)?(?:(\d+)s)?(?:_\d{6})?\.gcode$`)

// estimateDurationFromFilename parses OrcaSlicer duration tokens embedded in
// filenames such as `PGB-CARTRIDGE_PLA_7h42m.gcode` or `part_PLA_25m37s.gcode`.
func estimateDurationFromFilename(name string) float64 {
	m := reFilenameDuration.FindStringSubmatch(strings.ToLower(strings.TrimSpace(name)))
	if len(m) != 5 {
		return 0
	}
	var total float64
	if m[1] != "" {
		if v, err := strconv.Atoi(m[1]); err == nil {
			total += float64(v) * 86400
		}
	}
	if m[2] != "" {
		if v, err := strconv.Atoi(m[2]); err == nil {
			total += float64(v) * 3600
		}
	}
	if m[3] != "" {
		if v, err := strconv.Atoi(m[3]); err == nil {
			total += float64(v) * 60
		}
	}
	if m[4] != "" {
		if v, err := strconv.Atoi(m[4]); err == nil {
			total += float64(v)
		}
	}
	return total
}

func recordEstDurationSec(rec UploadRecord) float64 {
	if rec.Meta.EstTimeSec > 0 {
		return rec.Meta.EstTimeSec
	}
	return estimateDurationFromFilename(rec.SentName)
}

func zProfilePctAt(p ZLayerProgress) float64 {
	return 0.5*p.LinePct + 0.5*p.ExtPct
}

// lookupZProfilePct maps live printing Z and within-layer extruded filament
// (layerE) onto a G-code's precomputed ZProfile for accurate, non-linear %
// completion that matches the IVI touchscreen even on tapered/stepped parts.
func lookupZProfilePct(profile []ZLayerProgress, z, layerE float64) (float64, bool) {
	n := len(profile)
	if n == 0 || z < 0 || z >= 200 {
		return 0, false
	}
	clampPct := func(v float64) float64 {
		if v < 0 {
			return 0
		}
		if v > 99.5 {
			return 99.5
		}
		return v
	}
	if n == 1 {
		base := zProfilePctAt(profile[0])
		if profile[0].LayerE > 0.1 && layerE > 0 {
			frac := math.Min(0.98, layerE/profile[0].LayerE)
			return clampPct(base + frac*(99.5-base)), true
		}
		return clampPct(base), true
	}
	// At or above the final layer.
	last := profile[n-1]
	if z >= last.Z-0.05 {
		base := zProfilePctAt(last)
		if last.LayerE > 0.1 && layerE > 0 {
			frac := math.Min(0.98, layerE/last.LayerE)
			return clampPct(base + frac*(99.5-base)), true
		}
		return clampPct(math.Max(base, 99.0)), true
	}
	// Below first layer.
	if z < profile[0].Z-0.05 {
		if profile[0].Z > 0 {
			return clampPct((z / profile[0].Z) * zProfilePctAt(profile[0])), true
		}
		return 0, true
	}
	// Locate bracket [profile[i], profile[i+1]].
	idx := 0
	for i := 0; i < n-1; i++ {
		if z >= profile[i].Z-0.05 && z < profile[i+1].Z-0.05 {
			idx = i
			break
		}
	}
	p0 := profile[idx]
	p1 := profile[idx+1]
	pct0 := zProfilePctAt(p0)
	pct1 := zProfilePctAt(p1)
	if math.Abs(z-p0.Z) <= 0.05 && p0.LayerE > 0.1 && layerE > 0 {
		frac := math.Min(0.98, layerE/p0.LayerE)
		return clampPct(pct0 + frac*(pct1-pct0)), true
	}
	dz := p1.Z - p0.Z
	if dz > 0.001 {
		frac := math.Max(0, math.Min(1, (z-p0.Z)/dz))
		return clampPct(pct0 + frac*(pct1-pct0)), true
	}
	return clampPct(pct0), true
}

func effectiveMaxZ(meta GCodeMeta) float64 {
	if meta.PrintMaxZ > 0.1 {
		return meta.PrintMaxZ
	}
	return meta.MaxZ
}

// ScreenPrintTiming returns when the current touchscreen print began and
// whether the IDLE -> WORKING_SCREEN transition was directly observed.
func (sc *SerialController) ScreenPrintTiming() (time.Time, bool) {
	if sc == nil {
		return time.Time{}, false
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.screenPrintStartedAt, sc.screenPrintObserved
}

// inferTouchscreenJob correlates live passive USB telemetry (WorkingStatus, Z,
// NozzleTarget, BedTarget) with upload history to identify which file is
// printing on the IVI touchscreen and compute live % completion + ETA.
func (s *BridgeServer) inferTouchscreenJob(ss SerialState) *PrintJobStatus {
	if !ss.Connected || ss.WorkingStatus == "" || ss.WorkingStatus == "IDLE" {
		s.mu.Lock()
		s.pinnedScreenFile = ""
		s.mu.Unlock()
		return nil
	}

	now := s.Now()
	hist := s.getHistory()
	s.mu.Lock()
	pinned := s.pinnedScreenFile
	s.mu.Unlock()

	var matched *UploadRecord
	if pinned != "" {
		for i := range hist {
			if hist[i].SentName == pinned || hist[i].OriginalName == pinned {
				matched = &hist[i]
				break
			}
		}
	}
	if matched == nil && len(hist) > 0 {
		// 1. If a history item is explicitly marked "printing", always prefer it
		//    (persists across ivi-bridge restarts).
		for i := range hist {
			if hist[i].PrintStatus == "printing" {
				matched = &hist[i]
				break
			}
		}
	}
	if matched == nil && len(hist) > 0 {
		// 2. Prefer the most recent UNPRINTED upload whose MaxZ and target temps
		//    are compatible with live telemetry, then fall back to any compatible
		//    upload, and finally hist[0].
		for pass := 0; pass < 2 && matched == nil; pass++ {
			for i := range hist {
				rec := &hist[i]
				if pass == 0 && (rec.Printed || rec.PrintStatus == "printed") {
					continue
				}
				maxZ := effectiveMaxZ(rec.Meta)
				if maxZ > 0 && ss.Z > maxZ+1.5 && ss.Z < 200 {
					continue
				}
				if ss.BedTarget > 0 && rec.Meta.BedTemp != "" {
					if bt, err := strconv.ParseFloat(rec.Meta.BedTemp, 64); err == nil && math.Abs(bt-ss.BedTarget) > 15 {
						continue
					}
				}
				matched = rec
				break
			}
		}
		if matched == nil {
			matched = &hist[0]
		}
	}

	startedAt, observed := s.Serial.ScreenPrintTiming()
	job := &PrintJobStatus{
		Active:   true,
		Source:   "touchscreen",
		State:    "Printing",
		CurrentZ: ss.Z,
	}
	if matched == nil {
		job.FileName = "Touchscreen Print (" + ss.WorkingStatus + ")"
		if !startedAt.IsZero() {
			job.StartedAt = startedAt
			job.ElapsedSec = int(now.Sub(startedAt).Seconds())
		}
		return job
	}

	job.FileName = matched.SentName
	job.TotalLines = matched.Meta.TotalLines
	effMaxZ := effectiveMaxZ(matched.Meta)
	job.MaxZ = effMaxZ

	estSec := recordEstDurationSec(*matched)
	if estSec > 0 {
		job.EstTotalSec = int(math.Round(estSec))
	}

	// Z-height progress (valid once printing on bed, Z < 200mm to exclude home Z=234mm).
	// When we directly observed IDLE -> WORKING_SCREEN, ignore high start-gcode
	// approach Z values (e.g. Z=15mm descending from home Z=234mm) until the
	// nozzle actually reaches the bed (ScreenAtBed / Z <= 1.2mm), and never let
	// an early high-Z travel move (> effMaxZ+0.5 in the first few minutes) look
	// like 99.5% completion!
	waitingForBed := observed && !ss.ScreenAtBed && ss.Z > 1.2
	earlyStartTravel := observed && !startedAt.IsZero() && now.Sub(startedAt) < 3*time.Minute && effMaxZ > 0 && ss.Z > effMaxZ+0.5
	zUsable := !waitingForBed && !earlyStartTravel && ss.Z >= 0 && ss.Z < 200

	profilePct, hasProfile := 0.0, false
	if zUsable {
		profilePct, hasProfile = lookupZProfilePct(matched.Meta.ZProfile, ss.Z, ss.ScreenLayerE)
	}
	hasZ := zUsable && effMaxZ > 0.5
	zPct := 0.0
	if hasProfile {
		zPct = profilePct
		hasZ = true
	} else if hasZ {
		zPct = (ss.Z / effMaxZ) * 100.0
		if zPct > 99.5 {
			zPct = 99.5
		}
		if zPct < 0 {
			zPct = 0
		}
	}

	// Determine best elapsed time:
	// 1. If we directly observed IDLE -> WORKING_SCREEN, use that exact start time.
	// 2. Otherwise (e.g. ivi-bridge restarted mid-print), only fall back to the
	//    upload timestamp if it is consistent with live Z progress (within 25%);
	//    an older file uploaded hours earlier must use live Z progress instead
	//    of pretending the print started when it was uploaded!
	effectiveStart := startedAt
	hasReliableStart := observed && !startedAt.IsZero()
	if !hasReliableStart && !matched.Timestamp.IsZero() {
		age := now.Sub(matched.Timestamp).Seconds()
		maxAge := 24 * 3600.0
		if estSec > 0 {
			maxAge = math.Max(estSec*1.5, 3600.0)
		}
		if age >= 0 && age <= maxAge {
			consistentWithZ := true
			if hasZ && estSec > 0 {
				uploadPct := math.Min(99.5, (age/estSec)*100.0)
				if math.Abs(uploadPct-zPct) > 25.0 {
					consistentWithZ = false
				}
			}
			if consistentWithZ {
				effectiveStart = matched.Timestamp
				hasReliableStart = true
			}
		}
	}
	if !effectiveStart.IsZero() {
		job.StartedAt = effectiveStart
		job.ElapsedSec = int(math.Max(0, now.Sub(effectiveStart).Seconds()))
	}

	// Self-calibrating remaining time helper: blends OrcaSlicer's estimate at
	// very low completion (<15%) smoothly into actual observed pace.
	calcRemainingSec := func(pct float64) int {
		remByEst := 0.0
		if estSec > 0 {
			remByEst = estSec * math.Max(0, 1.0-pct/100.0)
		}
		if hasReliableStart && job.ElapsedSec > 30 && pct >= 2.0 {
			remByPace := float64(job.ElapsedSec) * (100.0 - pct) / pct
			if estSec <= 0 || pct >= 15.0 {
				return int(math.Round(math.Max(0, remByPace)))
			}
			w := (pct - 2.0) / 13.0
			return int(math.Round(math.Max(0, (1.0-w)*remByEst+w*remByPace)))
		}
		if estSec > 0 {
			return int(math.Round(math.Max(0, remByEst)))
		}
		return 0
	}

	if hasProfile && ss.Z > 0.05 {
		// Exact geometry-aware ZProfile + live within-layer E interpolation.
		job.Completion = profilePct
		job.EstimatedLeftSec = calcRemainingSec(profilePct)
		if !hasReliableStart && estSec > 0 {
			job.ElapsedSec = int(math.Round(estSec * (profilePct / 100.0)))
		}
		if job.EstimatedLeftSec > 0 {
			job.EstFinishAt = now.Add(time.Duration(job.EstimatedLeftSec) * time.Second)
		}
	} else if estSec > 0 {
		tPct := 0.0
		if hasReliableStart {
			tPct = (float64(job.ElapsedSec) / estSec) * 100.0
			if tPct > 99.5 {
				tPct = 99.5
			}
		}
		switch {
		case hasReliableStart && hasZ && ss.Z > 0.3:
			// Physical Z height is ground truth; if the printer is running
			// significantly faster than OrcaSlicer's estimate, trust Z directly
			// instead of letting a conservative slicer estimate drag % down.
			pct := 0.25*tPct + 0.75*zPct
			if zPct > tPct+5.0 {
				pct = zPct
			}
			job.Completion = pct
			job.EstimatedLeftSec = calcRemainingSec(pct)
		case hasReliableStart:
			job.Completion = tPct
			job.EstimatedLeftSec = int(math.Round(math.Max(0, estSec-float64(job.ElapsedSec))))
		case hasZ:
			job.Completion = zPct
			left := estSec * math.Max(0, 1.0-zPct/100.0)
			job.EstimatedLeftSec = int(math.Round(left))
			job.ElapsedSec = int(math.Round(estSec * (zPct / 100.0)))
		}
		if job.EstimatedLeftSec > 0 {
			job.EstFinishAt = now.Add(time.Duration(job.EstimatedLeftSec) * time.Second)
		}
	} else if hasZ {
		job.Completion = zPct
		if job.ElapsedSec > 30 && zPct > 1.0 {
			left := float64(job.ElapsedSec) * (100.0 - zPct) / zPct
			job.EstimatedLeftSec = int(math.Round(left))
			job.EstFinishAt = now.Add(time.Duration(job.EstimatedLeftSec) * time.Second)
		}
	}

	return job
}

// handleScreenJobPin lets any dashboard override which uploaded file is
// currently running on the IVI touchscreen (in case an older file was started).
func (s *BridgeServer) handleScreenJobPin(w http.ResponseWriter, r *http.Request) {
	if !s.authOK(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var body struct {
		FileName string `json:"file_name"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad JSON"})
		return
	}
	s.mu.Lock()
	s.pinnedScreenFile = strings.TrimSpace(body.FileName)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "file_name": body.FileName})
}
