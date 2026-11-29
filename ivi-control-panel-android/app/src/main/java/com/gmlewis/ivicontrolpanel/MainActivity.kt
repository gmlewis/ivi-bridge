package com.gmlewis.ivicontrolpanel

import android.content.Context
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.activity.compose.setContent
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableDoubleStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.util.Locale
import kotlin.math.abs
import kotlin.math.ceil
import kotlin.math.max
import kotlin.math.min

private const val COLD_EXTRUSION_MIN_C = 175.0

private val BgDark = Color(0xFF0F172A)
private val CardDark = Color(0xFF1E293B)
private val WellDark = Color(0xFF020617)
private val BorderSlate = Color(0xFF334155)
private val AccentCyan = Color(0xFF0284C7)
private val AccentCyanLight = Color(0xFF38BDF8)
private val AccentRed = Color(0xFFDC2626)
private val AccentRedDim = Color(0xFF991B1B)
private val AccentGreen = Color(0xFF059669)
private val AccentAmber = Color(0xFFD97706)
private val TextPrimary = Color(0xFFF8FAFC)
private val TextMuted = Color(0xFF94A3B8)

private val AppColors = darkColorScheme(
    primary = AccentCyan,
    secondary = AccentCyanLight,
    background = BgDark,
    surface = CardDark,
    onPrimary = Color.White,
    onBackground = TextPrimary,
    onSurface = TextPrimary
)

class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            MaterialTheme(colorScheme = AppColors) {
                Surface(modifier = Modifier.fillMaxSize(), color = BgDark) {
                    IviControlPanelApp()
                }
            }
        }
    }
}

@Composable
private fun IviControlPanelApp() {
    val context = LocalContext.current
    val prefs = remember { context.getSharedPreferences("ivi_control_panel", Context.MODE_PRIVATE) }
    val scope = rememberCoroutineScope()

    var bridgeUrl by remember {
        mutableStateOf(prefs.getString("bridge_url", BridgeApi.DEFAULT_URL) ?: BridgeApi.DEFAULT_URL)
    }
    var urlDraft by remember { mutableStateOf(bridgeUrl) }
    var activePage by remember { mutableStateOf<Int?>(null) } // null=Home, 0=Control, 1=Filament, 2=Console, 3=History
    var state by remember { mutableStateOf<BridgeState?>(null) }
    var busy by remember { mutableStateOf(false) }
    var notice by remember { mutableStateOf("") }
    var noticeError by remember { mutableStateOf(false) }

    // Two-tap safety confirmation state (auto-expires after 4s)
    var armedAction by remember { mutableStateOf<String?>(null) }
    var armJob by remember { mutableStateOf<Job?>(null) }

    var jogStep by remember { mutableDoubleStateOf(10.0) }
    var speedMode by remember { mutableIntStateOf(1) } // 0=Slow, 1=Normal, 2=Fast
    var nozzleDraft by remember { mutableStateOf("220") }
    var bedDraft by remember { mutableStateOf("60") }
    var extrudeLen by remember { mutableDoubleStateOf(10.0) }
    var extrudeSpeed by remember { mutableDoubleStateOf(180.0) }
    var extrudeSpeedDraft by remember { mutableStateOf("180") }
    var gcodeDraft by remember { mutableStateOf("") }

    // Filament Change Wizard state
    var wizardMaterial by remember { mutableStateOf("PLA") }
    var bowdenLen by remember { mutableIntStateOf(450) }
    var wizardNote by remember {
        mutableStateOf("Step 1: Pick PLA or PETG and heat the nozzle before unloading or loading.")
    }

    val serial = state?.serial
    val serialReady = serial?.enabled == true && serial.connected
    val wifiOnline = state?.status?.reachable == true
    val printJob = serial?.printJob
    val usbPrinting = printJob?.active == true && printJob.source != "touchscreen"
    val screenPrinting = (printJob?.active == true && printJob.source == "touchscreen") ||
        (serialReady && !serial?.workingStatus.isNullOrBlank() && serial?.workingStatus != "IDLE")
    val isPrinting = usbPrinting || screenPrinting
    val controlsEnabled = serialReady && !busy && !isPrinting
    val hotendHot = serialReady && (serial?.nozzleActual ?: 0.0) >= COLD_EXTRUSION_MIN_C
    val extrudeEnabled = controlsEnabled && hotendHot

    fun fmtDur(sec: Int): String {
        if (sec <= 0) return "—"
        val h = sec / 3600
        val m = (sec % 3600) / 60
        val s = sec % 60
        return when {
            h > 0 -> "${h}h ${m}m"
            m > 0 -> "${m}m ${s}s"
            else -> "${s}s"
        }
    }

    fun fmtFinishClock(iso: String): String {
        if (iso.isBlank()) return ""
        return try {
            val inst = java.time.OffsetDateTime.parse(iso).atZoneSameInstant(java.time.ZoneId.systemDefault())
            val fmt = java.time.format.DateTimeFormatter.ofPattern("h:mm a", Locale.US)
            inst.format(fmt)
        } catch (_: Exception) {
            ""
        }
    }

    fun setMsg(msg: String, isErr: Boolean = false) {
        notice = msg
        noticeError = isErr
    }

    fun requireTwoTap(key: String, label: String, onConfirmed: () -> Unit) {
        if (armedAction == key) {
            armJob?.cancel()
            armJob = null
            armedAction = null
            onConfirmed()
            return
        }
        armJob?.cancel()
        armedAction = key
        setMsg("Tap \"$label\" again within 4s to confirm.")
        armJob = scope.launch {
            delay(4000)
            armedAction = null
            armJob = null
        }
    }

    suspend fun pollOnce(showError: Boolean = false) {
        try {
            state = BridgeApi.fetchState(bridgeUrl)
            if (showError) setMsg("Connected to $bridgeUrl")
        } catch (e: Exception) {
            if (showError) setMsg("Bridge unreachable: ${e.message}", true)
        }
    }

    fun runAction(label: String, allowWhilePrinting: Boolean = false, block: suspend () -> Unit) {
        if (isPrinting && !allowWhilePrinting) {
            setMsg("Controls locked while printing (${serial?.workingStatus}).", true)
            return
        }
        scope.launch {
            busy = true
            try {
                block()
                setMsg(label)
                pollOnce(false)
            } catch (e: Exception) {
                setMsg(e.message ?: "Request failed", true)
            } finally {
                busy = false
            }
        }
    }

    suspend fun extrudeChunked(totalMm: Double, speed: Double, label: String) {
        val sign = if (totalMm >= 0) 1.0 else -1.0
        var remaining = abs(totalMm)
        val chunk = 150.0
        val totalChunks = max(1, ceil(remaining / chunk).toInt())
        var idx = 0
        while (remaining > 0.01) {
            idx++
            val step = min(chunk, remaining) * sign
            wizardNote = "$label ($idx/$totalChunks)..."
            BridgeApi.extrude(bridgeUrl, step, speed)
            remaining -= abs(step)
        }
    }

    LaunchedEffect(bridgeUrl) {
        while (true) {
            pollOnce(false)
            delay(2000)
        }
    }

    val isWide = LocalConfiguration.current.screenWidthDp >= 720

    BackHandler(enabled = activePage != null) {
        activePage = null
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .statusBarsPadding()
            .navigationBarsPadding()
            .imePadding()
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        if (activePage == null) {
        // Home Dashboard: Header + 2-tap E-STOP + Bridge URL + Telemetry + Navigation
        Card(
            colors = CardDefaults.cardColors(containerColor = CardDark),
            border = BorderStroke(1.dp, BorderSlate),
            shape = RoundedCornerShape(12.dp)
        ) {
            Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Text("IVI Control Panel", fontSize = 18.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                        Text(
                            text = serial?.firmware?.ifBlank { "Wi-Fi + USB Marlin Bridge" } ?: "Wi-Fi + USB Marlin Bridge",
                            fontSize = 11.sp,
                            color = TextMuted,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                    Spacer(Modifier.width(8.dp))
                    val estopArmed = armedAction == "estop"
                    Button(
                        onClick = {
                            requireTwoTap("estop", "CONFIRM E-STOP") {
                                runAction("EMERGENCY STOP (M112) SENT!", allowWhilePrinting = true) {
                                    BridgeApi.eStop(bridgeUrl)
                                }
                            }
                        },
                        colors = ButtonDefaults.buttonColors(containerColor = if (estopArmed) AccentRed else AccentRedDim),
                        border = if (estopArmed) BorderStroke(2.dp, Color(0xFFFEF08A)) else null,
                        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text(
                            if (estopArmed) "CONFIRM KILL!" else "E-STOP (Kill)",
                            fontWeight = FontWeight.Bold,
                            fontSize = 12.sp,
                            color = Color.White
                        )
                    }
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    StatusPill(
                        label = if (wifiOnline) "Wi-Fi: Online" else "Wi-Fi: Offline",
                        bg = if (wifiOnline) Color(0xFF064E3B) else Color(0xFF451A03)
                    )
                    StatusPill(
                        label = when {
                            printJob?.active == true -> {
                                val src = if (printJob.source == "touchscreen") "Screen" else "USB"
                                val eta = if (printJob.estimatedLeftSec > 0) " · ~${fmtDur(printJob.estimatedLeftSec)}" else ""
                                String.format(Locale.US, "%s: %.1f%%%s", src, printJob.completion, eta)
                            }
                            serialReady -> "USB: ${serial?.workingStatus?.ifBlank { "OK" }}"
                            else -> "USB: Off"
                        },
                        bg = when {
                            isPrinting -> Color(0xFF1E3A8A)
                            serialReady -> Color(0xFF064E3B)
                            else -> Color(0xFF451A03)
                        }
                    )
                    if (serialReady && serial != null) {
                        if (serial.atHome) {
                            StatusPill(label = "Homed", bg = Color(0xFF064E3B))
                        } else if (!serial.homed) {
                            StatusPill(label = "Unhomed", bg = Color(0xFF451A03))
                        }
                    }
                }

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    OutlinedTextField(
                        value = urlDraft,
                        onValueChange = { urlDraft = it },
                        singleLine = true,
                        modifier = Modifier.weight(1f),
                        label = { Text("ivi-bridge URL (Tailscale/LAN)", fontSize = 11.sp) },
                        colors = OutlinedTextFieldDefaults.colors(
                            focusedBorderColor = AccentCyanLight,
                            unfocusedBorderColor = BorderSlate,
                            focusedTextColor = TextPrimary,
                            unfocusedTextColor = TextPrimary
                        )
                    )
                    Button(
                        onClick = {
                            val norm = BridgeApi.normalizeUrl(urlDraft)
                            bridgeUrl = norm
                            urlDraft = norm
                            prefs.edit().putString("bridge_url", norm).apply()
                            scope.launch { pollOnce(true) }
                        },
                        colors = ButtonDefaults.buttonColors(containerColor = AccentCyan),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("Connect", fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                    }
                }
            }
        }

        // Print-Active Progress & Lockout Banner
        if (isPrinting) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(Color(0xFF1E3A8A), RoundedCornerShape(8.dp))
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                if (printJob?.active == true) {
                    val srcLabel = if (printJob.source == "touchscreen") "TOUCHSCREEN" else "USB"
                    val finishStr = fmtFinishClock(printJob.estFinishAt)
                    val etaText = buildString {
                        append(String.format(Locale.US, "%s PRINT %.1f%%", srcLabel, printJob.completion))
                        if (printJob.estimatedLeftSec > 0) {
                            append(" · Est. Left: ~${fmtDur(printJob.estimatedLeftSec)}")
                        }
                        if (finishStr.isNotEmpty()) {
                            append(" (Finish ~$finishStr)")
                        }
                    }
                    Text(
                        etaText,
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Bold,
                        color = Color(0xFFE0F2FE)
                    )
                    // Visual progress bar matching the OrcaSlicer Device tab
                    val frac = (printJob.completion / 100.0).toFloat().coerceIn(0f, 1f)
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(10.dp)
                            .background(Color(0xFF0F172A), RoundedCornerShape(999.dp))
                    ) {
                        Box(
                            modifier = Modifier
                                .fillMaxWidth(frac)
                                .height(10.dp)
                                .background(Color(0xFF38BDF8), RoundedCornerShape(999.dp))
                        )
                    }
                    Text(
                        printJob.fileName +
                            (if (printJob.maxZ > 0) String.format(Locale.US, " · Z %.2f / %.2f mm", printJob.currentZ, printJob.maxZ) else "") +
                            (if (printJob.elapsedSec > 0) " · Elapsed ${fmtDur(printJob.elapsedSec)}" else ""),
                        fontSize = 10.5.sp,
                        color = Color(0xFFBAE6FD)
                    )
                    if (usbPrinting) {
                        val cancelArmed = armedAction == "cancel_print"
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(top = 4.dp),
                            horizontalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            val isPaused = printJob.state == "Paused"
                            Button(
                                onClick = {
                                    val cmd = if (isPaused) "resume" else "pause"
                                    runAction("Print $cmd sent", allowWhilePrinting = true) {
                                        BridgeApi.sendJobCommand(bridgeUrl, cmd)
                                    }
                                },
                                colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF1D4ED8)),
                                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(
                                    if (isPaused) "Resume Print" else "Pause Print",
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.SemiBold,
                                    color = Color.White
                                )
                            }
                            Button(
                                onClick = {
                                    requireTwoTap("cancel_print", "Tap again to cancel print & home") {
                                        runAction("Cancelling print & homing...", allowWhilePrinting = true) {
                                            BridgeApi.sendJobCommand(bridgeUrl, "cancel")
                                        }
                                    }
                                },
                                colors = ButtonDefaults.buttonColors(containerColor = if (cancelArmed) AccentRed else AccentRedDim),
                                border = if (cancelArmed) BorderStroke(2.dp, Color(0xFFFEF08A)) else null,
                                contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                                shape = RoundedCornerShape(8.dp)
                            ) {
                                Text(
                                    if (cancelArmed) "CONFIRM CANCEL!" else "Cancel Print (Stop & Home)",
                                    fontSize = 11.5.sp,
                                    fontWeight = FontWeight.Bold,
                                    color = Color.White
                                )
                            }
                        }
                    }
                } else {
                    Text(
                        "PRINT IN PROGRESS (${serial?.workingStatus}) — Monitor-only mode: controls locked to protect your print.",
                        fontSize = 11.sp,
                        fontWeight = FontWeight.Bold,
                        color = Color(0xFFE0F2FE)
                    )
                }
            }
        }

        // Live Telemetry Strip
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            TelemetryCard(
                modifier = Modifier.weight(1f),
                label = "NOZZLE",
                value = if (serialReady && serial != null) String.format(Locale.US, "%.1f°C", serial.nozzleActual) else "—",
                sub = if (serialReady && serial != null) "/ ${serial.nozzleTarget.toInt()}°C" else "",
                accent = if ((serial?.nozzleTarget ?: 0.0) > 0) Color(0xFFFB7185) else TextPrimary
            )
            TelemetryCard(
                modifier = Modifier.weight(1f),
                label = "BED",
                value = if (serialReady && serial != null) String.format(Locale.US, "%.1f°C", serial.bedActual) else "—",
                sub = if (serialReady && serial != null) "/ ${serial.bedTarget.toInt()}°C" else "",
                accent = if ((serial?.bedTarget ?: 0.0) > 0) Color(0xFFFBBF24) else TextPrimary
            )
            TelemetryCard(
                modifier = Modifier.weight(1.4f),
                label = "XYZ POSITION",
                value = if (serialReady && serial != null) {
                    String.format(Locale.US, "%.1f, %.1f, %.1f", serial.x, serial.y, serial.z)
                } else "—",
                sub = if (serialReady && serial != null) "Fan ${serial.fanPercent}%" else "",
                accent = AccentCyanLight
            )
        }

        // Navigation buttons to dedicated full-screen pages
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                HomeNavButton("Control", "Jog · Temps · Extrude · Fan", Modifier.weight(1f)) { activePage = 0 }
                HomeNavButton("Filament", "Load · Unload · Purge Wizard", Modifier.weight(1f)) { activePage = 1 }
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                HomeNavButton("Console", "Marlin USB Serial Terminal", Modifier.weight(1f)) { activePage = 2 }
                HomeNavButton(
                    "History (${state?.history?.size ?: 0})",
                    "Uploaded Files · Printed Status",
                    Modifier.weight(1f)
                ) { activePage = 3 }
            }
        }

        if (notice.isNotBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(if (noticeError) Color(0xFF4C0519) else Color(0xFF064E3B), RoundedCornerShape(8.dp))
                    .padding(horizontal = 10.dp, vertical = 6.dp)
            ) {
                Text(notice, fontSize = 12.sp, color = TextPrimary, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
        }
        } else {
        // Full-screen Subpage Top Bar: <- Back + Title + Live Temps
        val pageTitle = when (activePage) {
            0 -> "Control"
            1 -> "Filament"
            2 -> "Console"
            else -> "Upload History (${state?.history?.size ?: 0})"
        }
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically
            ) {
                Button(
                    onClick = { activePage = null },
                    colors = ButtonDefaults.buttonColors(containerColor = CardDark, contentColor = TextPrimary),
                    border = BorderStroke(1.dp, BorderSlate),
                    contentPadding = PaddingValues(horizontal = 12.dp, vertical = 6.dp),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("← Back", fontSize = 13.sp, fontWeight = FontWeight.SemiBold)
                }
                Text(pageTitle, fontSize = 17.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
            }
            if (serialReady && serial != null) {
                StatusPill(
                    label = String.format(Locale.US, "N %.0f° · B %.0f°", serial.nozzleActual, serial.bedActual),
                    bg = CardDark
                )
            }
        }

        if (notice.isNotBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(if (noticeError) Color(0xFF4C0519) else Color(0xFF064E3B), RoundedCornerShape(8.dp))
                    .padding(horizontal = 10.dp, vertical = 6.dp)
            ) {
                Text(notice, fontSize = 12.sp, color = TextPrimary, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
        }

        // Full-screen Page Body
        when (activePage) {
            0 -> {
                val scroll = rememberScrollState()
                Column(
                    modifier = Modifier
                        .weight(1f)
                        .verticalScroll(scroll),
                    verticalArrangement = Arrangement.spacedBy(10.dp)
                ) {
                    val onJogAction: (String, Int) -> Unit = { axis, sign ->
                        val feed = when (speedMode) {
                            0 -> if (axis == "Z") 600.0 else 1200.0
                            2 -> if (axis == "Z") 3000.0 else 6000.0
                            else -> if (axis == "Z") 1500.0 else 3000.0
                        }
                        val dist = jogStep * sign
                        runAction("Jogged $axis ${if (dist > 0) "+" else ""}$dist mm") {
                            BridgeApi.jog(bridgeUrl, axis, dist, feed)
                        }
                    }
                    val onHomeAction: () -> Unit = {
                        requireTwoTap("home", "HOME") {
                            runAction("Homed all towers (G28)") { BridgeApi.home(bridgeUrl) }
                        }
                    }
                    val onMotorsOffAction: () -> Unit = {
                        requireTwoTap("motors", "Motors Off") {
                            runAction("Motors disabled (M84)") { BridgeApi.motorsOff(bridgeUrl) }
                        }
                    }
                    val onTempAction: (String, Int) -> Unit = { heater, target ->
                        runAction("${heater.replaceFirstChar { it.uppercase() }} set to $target°C") {
                            BridgeApi.setTemp(bridgeUrl, heater, target)
                        }
                    }
                    val onCooldownAction: () -> Unit = {
                        runAction("Cooldown: Nozzle 0°C, Bed 0°C, Fan Off") {
                            BridgeApi.setTemp(bridgeUrl, "nozzle", 0)
                            BridgeApi.setTemp(bridgeUrl, "bed", 0)
                            BridgeApi.setFan(bridgeUrl, 0)
                        }
                    }
                    val onExtrudeAction: (Int) -> Unit = { sign ->
                        val spd = extrudeSpeedDraft.toDoubleOrNull()?.takeIf { it > 0 } ?: extrudeSpeed
                        val verb = if (sign > 0) "Extruded" else "Retracted"
                        runAction("$verb ${extrudeLen.toInt()} mm @ ${spd.toInt()} mm/min") {
                            BridgeApi.extrude(bridgeUrl, extrudeLen * sign, spd)
                        }
                    }

                    if (isWide) {
                        Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                MotionCard(
                                    enabled = controlsEnabled,
                                    homeArmed = armedAction == "home",
                                    motorsArmed = armedAction == "motors",
                                    jogStep = jogStep,
                                    speedMode = speedMode,
                                    zPos = serial?.z,
                                    onStepChange = { jogStep = it },
                                    onSpeedChange = { speedMode = it },
                                    onJog = onJogAction,
                                    onHome = onHomeAction,
                                    onMotorsOff = onMotorsOffAction
                                )
                                BabystepFanCard(
                                    enabled = controlsEnabled,
                                    fanPercent = serial?.fanPercent ?: 0,
                                    onBabystep = { d ->
                                        runAction("Z babystep ${if (d > 0) "+" else ""}$d mm") {
                                            BridgeApi.babystep(bridgeUrl, d)
                                        }
                                    },
                                    onFan = { pct ->
                                        runAction("Part fan $pct%") { BridgeApi.setFan(bridgeUrl, pct) }
                                    }
                                )
                            }
                            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                ThermalCard(
                                    enabled = controlsEnabled,
                                    nozzleDraft = nozzleDraft,
                                    bedDraft = bedDraft,
                                    onNozzleDraft = { nozzleDraft = it },
                                    onBedDraft = { bedDraft = it },
                                    onSetTemp = onTempAction,
                                    onCooldownAll = onCooldownAction
                                )
                                ExtruderCard(
                                    enabled = extrudeEnabled,
                                    hotendHot = hotendHot,
                                    extrudeLen = extrudeLen,
                                    extrudeSpeed = extrudeSpeed,
                                    extrudeSpeedDraft = extrudeSpeedDraft,
                                    onLenChange = { extrudeLen = it },
                                    onSpeedChange = { spd ->
                                        extrudeSpeed = spd
                                        extrudeSpeedDraft = spd.toInt().toString()
                                    },
                                    onSpeedDraft = { txt ->
                                        extrudeSpeedDraft = txt
                                        txt.toDoubleOrNull()?.takeIf { it > 0 }?.let { extrudeSpeed = it }
                                    },
                                    onExtrude = onExtrudeAction
                                )
                            }
                        }
                    } else {
                        MotionCard(
                            enabled = controlsEnabled,
                            homeArmed = armedAction == "home",
                            motorsArmed = armedAction == "motors",
                            jogStep = jogStep,
                            speedMode = speedMode,
                            zPos = serial?.z,
                            onStepChange = { jogStep = it },
                            onSpeedChange = { speedMode = it },
                            onJog = onJogAction,
                            onHome = onHomeAction,
                            onMotorsOff = onMotorsOffAction
                        )
                        ThermalCard(
                            enabled = controlsEnabled,
                            nozzleDraft = nozzleDraft,
                            bedDraft = bedDraft,
                            onNozzleDraft = { nozzleDraft = it },
                            onBedDraft = { bedDraft = it },
                            onSetTemp = onTempAction,
                            onCooldownAll = onCooldownAction
                        )
                        ExtruderCard(
                            enabled = extrudeEnabled,
                            hotendHot = hotendHot,
                            extrudeLen = extrudeLen,
                            extrudeSpeed = extrudeSpeed,
                            extrudeSpeedDraft = extrudeSpeedDraft,
                            onLenChange = { extrudeLen = it },
                            onSpeedChange = { spd ->
                                extrudeSpeed = spd
                                extrudeSpeedDraft = spd.toInt().toString()
                            },
                            onSpeedDraft = { txt ->
                                extrudeSpeedDraft = txt
                                txt.toDoubleOrNull()?.takeIf { it > 0 }?.let { extrudeSpeed = it }
                            },
                            onExtrude = onExtrudeAction
                        )
                        BabystepFanCard(
                            enabled = controlsEnabled,
                            fanPercent = serial?.fanPercent ?: 0,
                            onBabystep = { d ->
                                runAction("Z babystep ${if (d > 0) "+" else ""}$d mm") {
                                    BridgeApi.babystep(bridgeUrl, d)
                                }
                            },
                            onFan = { pct ->
                                runAction("Part fan $pct%") { BridgeApi.setFan(bridgeUrl, pct) }
                            }
                        )
                    }
                    Spacer(Modifier.height(64.dp))
                }
            }

            1 -> {
                FilamentWizardTab(
                    modifier = Modifier.weight(1f),
                    controlsEnabled = controlsEnabled,
                    extrudeEnabled = extrudeEnabled,
                    hotendHot = hotendHot,
                    busy = busy,
                    nozzleActual = serial?.nozzleActual ?: 0.0,
                    nozzleTarget = serial?.nozzleTarget ?: 0.0,
                    material = wizardMaterial,
                    bowdenLen = bowdenLen,
                    statusNote = wizardNote,
                    onHeat = { mat, target ->
                        wizardMaterial = mat
                        nozzleDraft = target.toString()
                        wizardNote = "Heating nozzle to ${target}°C for $mat... wait until ≥ ${COLD_EXTRUSION_MIN_C.toInt()}°C."
                        runAction("Nozzle target set to ${target}°C") {
                            BridgeApi.setTemp(bridgeUrl, "nozzle", target)
                        }
                    },
                    onBowdenLen = { bowdenLen = it },
                    onUnload = {
                        runAction("Filament unloaded cleanly.") {
                            wizardNote = "Tip-shaping micro-purge (+5 mm)..."
                            BridgeApi.extrude(bridgeUrl, 5.0, 120.0)
                            wizardNote = "Fast pull out of melt zone (-20 mm)..."
                            BridgeApi.extrude(bridgeUrl, -20.0, 900.0)
                            extrudeChunked(-bowdenLen.toDouble(), 1200.0, "Retracting Bowden (-$bowdenLen mm)")
                            wizardNote = "Unloaded! Pull old spool free, cut new tip at 45°, feed past filament sensor into gears, then tap Load."
                        }
                    },
                    onLoad = {
                        runAction("Filament loaded and purged.") {
                            val fastFeed = max(50, bowdenLen - 30)
                            extrudeChunked(fastFeed.toDouble(), 1200.0, "Fast-feeding Bowden (+$fastFeed mm)")
                            wizardNote = "Slow purging melt zone (+40 mm @ 120 mm/min)..."
                            BridgeApi.extrude(bridgeUrl, 40.0, 120.0)
                            wizardNote = "Loaded & purged! Tap Purge +15 mm until color is clean, or tap Cooldown Nozzle."
                        }
                    },
                    onPurgeMore = {
                        runAction("Purged +15 mm @ 120 mm/min") {
                            BridgeApi.extrude(bridgeUrl, 15.0, 120.0)
                        }
                    },
                    onCooldownNozzle = {
                        runAction("Nozzle target set to 0°C") {
                            BridgeApi.setTemp(bridgeUrl, "nozzle", 0)
                        }
                    }
                )
            }

            2 -> {
                ConsoleTab(
                    modifier = Modifier.weight(1f),
                    enabled = controlsEnabled,
                    clearEnabled = serialReady && !busy,
                    lines = serial?.console ?: emptyList(),
                    gcodeDraft = gcodeDraft,
                    onDraftChange = { gcodeDraft = it },
                    onSend = { cmd ->
                        val line = cmd.trim()
                        if (line.isNotEmpty()) {
                            gcodeDraft = ""
                            runAction("Sent: $line") { BridgeApi.sendGCode(bridgeUrl, line) }
                        }
                    },
                    onClear = {
                        runAction("Console cleared", allowWhilePrinting = true) { BridgeApi.clearConsole(bridgeUrl) }
                    }
                )
            }

            else -> {
                HistoryTab(
                    modifier = Modifier.weight(1f),
                    state = state,
                    busy = busy,
                    onToggleTransform = {
                        val next = !(state?.autoTransform ?: true)
                        runAction("Auto-transform ${if (next) "ON" else "OFF"}", allowWhilePrinting = true) {
                            BridgeApi.updateSettings(bridgeUrl, autoTransform = next)
                        }
                    },
                    onToggleUnique = {
                        val next = !(state?.uniqueNames ?: true)
                        runAction("Unique names ${if (next) "ON" else "OFF"}", allowWhilePrinting = true) {
                            BridgeApi.updateSettings(bridgeUrl, uniqueNames = next)
                        }
                    },
                    onClearHistory = {
                        runAction("Cleared upload history", allowWhilePrinting = true) { BridgeApi.clearHistory(bridgeUrl) }
                    },
                    onTogglePrinted = { rec ->
                        val cur = rec.printStatus.ifBlank { if (rec.printed) "printed" else "" }
                        val msg = when (cur) {
                            "" -> "Marked printing (pinned active): ${rec.sentName}"
                            "printing" -> "Marked printed: ${rec.sentName}"
                            else -> "Reset to unprinted: ${rec.sentName}"
                        }
                        runAction(msg, allowWhilePrinting = true) {
                            BridgeApi.toggleHistoryPrinted(bridgeUrl, rec.sentName, rec.timestamp)
                        }
                    },
                    onRemoveHistory = { rec ->
                        runAction("Removed from history: ${rec.sentName}", allowWhilePrinting = true) {
                            BridgeApi.removeHistoryItem(bridgeUrl, rec.sentName, rec.timestamp)
                        }
                    }
                )
            }
        }
        }
    }
}

@Composable
private fun HomeNavButton(title: String, subtitle: String, modifier: Modifier, onClick: () -> Unit) {
    Button(
        onClick = onClick,
        modifier = modifier.height(74.dp),
        colors = ButtonDefaults.buttonColors(containerColor = CardDark, contentColor = TextPrimary),
        border = BorderStroke(1.dp, AccentCyan),
        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 10.dp),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(
            modifier = Modifier.fillMaxWidth(),
            verticalArrangement = Arrangement.spacedBy(2.dp)
        ) {
            Text(title, fontSize = 15.sp, fontWeight = FontWeight.Bold, color = AccentCyanLight)
            Text(subtitle, fontSize = 11.sp, color = TextMuted, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun StatusPill(label: String, bg: Color) {
    Box(
        modifier = Modifier
            .background(bg, RoundedCornerShape(999.dp))
            .padding(horizontal = 10.dp, vertical = 4.dp)
    ) {
        Text(label, fontSize = 11.sp, fontWeight = FontWeight.SemiBold, color = TextPrimary)
    }
}

@Composable
private fun TelemetryCard(modifier: Modifier, label: String, value: String, sub: String, accent: Color) {
    Card(
        modifier = modifier,
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(10.dp)
    ) {
        Column(modifier = Modifier.padding(10.dp)) {
            Text(label, fontSize = 10.sp, fontWeight = FontWeight.Bold, color = TextMuted)
            Text(value, fontSize = 16.sp, fontWeight = FontWeight.Bold, color = accent, maxLines = 1)
            if (sub.isNotBlank()) {
                Text(sub, fontSize = 11.sp, color = TextMuted, maxLines = 1)
            }
        }
    }
}

@Composable
private fun TabButton(title: String, selected: Boolean, modifier: Modifier, onClick: () -> Unit) {
    Button(
        onClick = onClick,
        modifier = modifier,
        colors = ButtonDefaults.buttonColors(
            containerColor = if (selected) AccentCyan else CardDark,
            contentColor = if (selected) Color.White else TextMuted
        ),
        border = BorderStroke(1.dp, if (selected) AccentCyanLight else BorderSlate),
        shape = RoundedCornerShape(8.dp),
        contentPadding = PaddingValues(vertical = 8.dp, horizontal = 4.dp)
    ) {
        Text(title, fontSize = 11.sp, fontWeight = FontWeight.Bold, maxLines = 1)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun MotionCard(
    enabled: Boolean,
    homeArmed: Boolean,
    motorsArmed: Boolean,
    jogStep: Double,
    speedMode: Int,
    zPos: Double?,
    onStepChange: (Double) -> Unit,
    onSpeedChange: (Int) -> Unit,
    onJog: (String, Int) -> Unit,
    onHome: () -> Unit,
    onMotorsOff: () -> Unit
) {
    Card(
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Toolhead & Homing", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                OutlinedButton(
                    onClick = onMotorsOff,
                    enabled = enabled,
                    border = BorderStroke(if (motorsArmed) 2.dp else 1.dp, if (motorsArmed) Color(0xFFFEF08A) else BorderSlate),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text(
                        if (motorsArmed) "Confirm M84?" else "Motors Off",
                        fontSize = 11.sp,
                        color = if (motorsArmed) Color(0xFFFEF08A) else TextPrimary
                    )
                }
            }

            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(0.1, 1.0, 10.0, 50.0).forEach { step ->
                    val label = if (step < 1.0) "${step}mm" else "${step.toInt()}mm"
                    ChoiceChipBtn(label, jogStep == step) { onStepChange(step) }
                }
                Spacer(Modifier.width(4.dp))
                listOf("Slow", "Normal", "Fast").forEachIndexed { idx, name ->
                    ChoiceChipBtn(name, speedMode == idx) { onSpeedChange(idx) }
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceEvenly,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    JogBtn("+Y", enabled) { onJog("Y", 1) }
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        JogBtn("-X", enabled) { onJog("X", -1) }
                        Button(
                            onClick = onHome,
                            enabled = enabled,
                            modifier = Modifier.size(64.dp, 48.dp),
                            colors = ButtonDefaults.buttonColors(containerColor = if (homeArmed) AccentAmber else AccentCyan),
                            border = if (homeArmed) BorderStroke(2.dp, Color(0xFFFEF08A)) else null,
                            shape = RoundedCornerShape(10.dp),
                            contentPadding = PaddingValues(0.dp)
                        ) {
                            Text(if (homeArmed) "SURE?" else "HOME", fontSize = 12.sp, fontWeight = FontWeight.Bold)
                        }
                        JogBtn("+X", enabled) { onJog("X", 1) }
                    }
                    JogBtn("-Y", enabled) { onJog("Y", -1) }
                }

                Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Text("Z AXIS", fontSize = 11.sp, fontWeight = FontWeight.Bold, color = TextMuted)
                    JogBtn("+Z", enabled, widthDp = 76) { onJog("Z", 1) }
                    Text(
                        text = zPos?.let { String.format(Locale.US, "%.1f", it) } ?: "—",
                        fontSize = 14.sp,
                        fontWeight = FontWeight.Bold,
                        color = AccentCyanLight
                    )
                    JogBtn("-Z", enabled, widthDp = 76) { onJog("Z", -1) }
                }
            }
        }
    }
}

@Composable
private fun JogBtn(label: String, enabled: Boolean, widthDp: Int = 64, onClick: () -> Unit) {
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = Modifier.size(widthDp.dp, 48.dp),
        colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF334155)),
        shape = RoundedCornerShape(10.dp),
        contentPadding = PaddingValues(0.dp)
    ) {
        Text(label, fontSize = 14.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ThermalCard(
    enabled: Boolean,
    nozzleDraft: String,
    bedDraft: String,
    onNozzleDraft: (String) -> Unit,
    onBedDraft: (String) -> Unit,
    onSetTemp: (String, Int) -> Unit,
    onCooldownAll: () -> Unit
) {
    Card(
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Temperature Control", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                OutlinedButton(
                    onClick = onCooldownAll,
                    enabled = enabled,
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("Cooldown All", fontSize = 11.sp, color = AccentCyanLight)
                }
            }

            Text("Nozzle (Hotend)", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = TextMuted)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(0, 180, 210, 220, 240).forEach { t ->
                    Button(
                        onClick = {
                            onNozzleDraft(t.toString())
                            onSetTemp("nozzle", t)
                        },
                        enabled = enabled,
                        colors = ButtonDefaults.buttonColors(containerColor = if (t == 0) Color(0xFF334155) else Color(0xFF7F1D1D)),
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text(if (t == 0) "Off" else "${t}°C", fontSize = 12.sp)
                    }
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                OutlinedTextField(
                    value = nozzleDraft,
                    onValueChange = onNozzleDraft,
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.width(100.dp),
                    label = { Text("°C", fontSize = 11.sp) }
                )
                Button(
                    onClick = { onSetTemp("nozzle", nozzleDraft.toIntOrNull() ?: 0) },
                    enabled = enabled,
                    colors = ButtonDefaults.buttonColors(containerColor = AccentCyan),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("Set Nozzle", fontSize = 12.sp)
                }
            }

            Text("Heated Bed", fontSize = 12.sp, fontWeight = FontWeight.SemiBold, color = TextMuted)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(0, 50, 60, 75, 80).forEach { t ->
                    Button(
                        onClick = {
                            onBedDraft(t.toString())
                            onSetTemp("bed", t)
                        },
                        enabled = enabled,
                        colors = ButtonDefaults.buttonColors(containerColor = if (t == 0) Color(0xFF334155) else Color(0xFF78350F)),
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text(if (t == 0) "Off" else "${t}°C", fontSize = 12.sp)
                    }
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                OutlinedTextField(
                    value = bedDraft,
                    onValueChange = onBedDraft,
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                    modifier = Modifier.width(100.dp),
                    label = { Text("°C", fontSize = 11.sp) }
                )
                Button(
                    onClick = { onSetTemp("bed", bedDraft.toIntOrNull() ?: 0) },
                    enabled = enabled,
                    colors = ButtonDefaults.buttonColors(containerColor = AccentCyan),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("Set Bed", fontSize = 12.sp)
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ExtruderCard(
    enabled: Boolean,
    hotendHot: Boolean,
    extrudeLen: Double,
    extrudeSpeed: Double,
    extrudeSpeedDraft: String,
    onLenChange: (Double) -> Unit,
    onSpeedChange: (Double) -> Unit,
    onSpeedDraft: (String) -> Unit,
    onExtrude: (Int) -> Unit
) {
    Card(
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Filament / Extruder", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                Text(
                    if (hotendHot) "Hotend ready" else "Locked < ${COLD_EXTRUSION_MIN_C.toInt()}°C",
                    fontSize = 11.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = if (hotendHot) Color(0xFF34D399) else Color(0xFFFBBF24)
                )
            }

            Text("Length (mm)", fontSize = 12.sp, color = TextMuted)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(1.0, 5.0, 10.0, 25.0, 50.0).forEach { len ->
                    ChoiceChipBtn("${len.toInt()}mm", extrudeLen == len) { onLenChange(len) }
                }
            }

            Text("Extruder Speed (mm/min)", fontSize = 12.sp, color = TextMuted)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(60.0, 180.0, 300.0, 600.0).forEach { spd ->
                    ChoiceChipBtn("${spd.toInt()}", extrudeSpeed == spd) { onSpeedChange(spd) }
                }
            }
            OutlinedTextField(
                value = extrudeSpeedDraft,
                onValueChange = onSpeedDraft,
                singleLine = true,
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                modifier = Modifier.width(140.dp),
                label = { Text("Custom mm/min", fontSize = 11.sp) }
            )

            Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                Button(
                    onClick = { onExtrude(-1) },
                    enabled = enabled,
                    modifier = Modifier.weight(1f),
                    colors = ButtonDefaults.buttonColors(containerColor = AccentAmber),
                    shape = RoundedCornerShape(10.dp)
                ) {
                    Text("Retract -${extrudeLen.toInt()} mm", fontWeight = FontWeight.Bold, fontSize = 13.sp)
                }
                Button(
                    onClick = { onExtrude(1) },
                    enabled = enabled,
                    modifier = Modifier.weight(1f),
                    colors = ButtonDefaults.buttonColors(containerColor = AccentGreen),
                    shape = RoundedCornerShape(10.dp)
                ) {
                    Text("Extrude +${extrudeLen.toInt()} mm", fontWeight = FontWeight.Bold, fontSize = 13.sp)
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun FilamentWizardTab(
    modifier: Modifier,
    controlsEnabled: Boolean,
    extrudeEnabled: Boolean,
    hotendHot: Boolean,
    busy: Boolean,
    nozzleActual: Double,
    nozzleTarget: Double,
    material: String,
    bowdenLen: Int,
    statusNote: String,
    onHeat: (String, Int) -> Unit,
    onBowdenLen: (Int) -> Unit,
    onUnload: () -> Unit,
    onLoad: () -> Unit,
    onPurgeMore: () -> Unit,
    onCooldownNozzle: () -> Unit
) {
    val scroll = rememberScrollState()
    Column(
        modifier = modifier.verticalScroll(scroll),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        Card(
            colors = CardDefaults.cardColors(containerColor = CardDark),
            border = BorderStroke(1.dp, BorderSlate),
            shape = RoundedCornerShape(12.dp)
        ) {
            Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Text("Filament Change Wizard", fontSize = 16.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                    Text(
                        String.format(Locale.US, "%.1f°C / %.0f°C", nozzleActual, nozzleTarget),
                        fontSize = 12.sp,
                        fontWeight = FontWeight.Bold,
                        color = if (hotendHot) Color(0xFF34D399) else Color(0xFFFBBF24)
                    )
                }

                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(BgDark, RoundedCornerShape(8.dp))
                        .padding(10.dp)
                ) {
                    Text(statusNote, fontSize = 12.sp, color = Color(0xFFE0F2FE))
                }

                // Step 1
                Text("Step 1 — Select Material & Heat", fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Button(
                        onClick = { onHeat("PLA", 220) },
                        enabled = controlsEnabled,
                        colors = ButtonDefaults.buttonColors(containerColor = if (material == "PLA") Color(0xFF7F1D1D) else Color(0xFF334155)),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("Heat PLA (220°C)", fontSize = 12.sp, fontWeight = FontWeight.Bold)
                    }
                    Button(
                        onClick = { onHeat("PETG", 240) },
                        enabled = controlsEnabled,
                        colors = ButtonDefaults.buttonColors(containerColor = if (material == "PETG") Color(0xFF7F1D1D) else Color(0xFF334155)),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("Heat PETG (240°C)", fontSize = 12.sp, fontWeight = FontWeight.Bold)
                    }
                }
                Text("Bowden Tube Length", fontSize = 11.sp, color = TextMuted)
                FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    listOf(350, 450, 550).forEach { len ->
                        ChoiceChipBtn("${len}mm", bowdenLen == len) { onBowdenLen(len) }
                    }
                }

                // Step 2
                Text("Step 2 — Unload Old Filament", fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                Text(
                    "Micro-purges +5 mm, pulls -20 mm fast out of the melt zone to prevent clogs, then retracts -$bowdenLen mm.",
                    fontSize = 11.sp,
                    color = TextMuted
                )
                Button(
                    onClick = onUnload,
                    enabled = extrudeEnabled,
                    modifier = Modifier.fillMaxWidth(),
                    colors = ButtonDefaults.buttonColors(containerColor = AccentAmber),
                    shape = RoundedCornerShape(10.dp)
                ) {
                    Text(
                        if (busy) "Working..." else "Unload Old Filament (-${bowdenLen + 20} mm)",
                        fontWeight = FontWeight.Bold,
                        fontSize = 13.sp
                    )
                }

                // Step 3
                Text("Step 3 — Insert New Spool", fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                Text(
                    "1. Pull old filament free.\n2. Cut new tip at 45°.\n3. Feed through filament sensor until gears grip, then tap Load below.",
                    fontSize = 11.sp,
                    color = TextMuted
                )

                // Step 4
                Text("Step 4 — Load, Purge & Finish", fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                Button(
                    onClick = onLoad,
                    enabled = extrudeEnabled,
                    modifier = Modifier.fillMaxWidth(),
                    colors = ButtonDefaults.buttonColors(containerColor = AccentGreen),
                    shape = RoundedCornerShape(10.dp)
                ) {
                    Text(
                        if (busy) "Working..." else "Load & Purge (+${bowdenLen + 10} mm)",
                        fontWeight = FontWeight.Bold,
                        fontSize = 13.sp
                    )
                }
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                    Button(
                        onClick = onPurgeMore,
                        enabled = extrudeEnabled,
                        modifier = Modifier.weight(1f),
                        colors = ButtonDefaults.buttonColors(containerColor = AccentCyan),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("Purge +15 mm", fontSize = 12.sp, fontWeight = FontWeight.Bold)
                    }
                    OutlinedButton(
                        onClick = onCooldownNozzle,
                        enabled = controlsEnabled,
                        modifier = Modifier.weight(1f),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("Cooldown Nozzle", fontSize = 12.sp, color = AccentCyanLight)
                    }
                }
            }
        }
        Spacer(Modifier.height(64.dp))
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun BabystepFanCard(
    enabled: Boolean,
    fanPercent: Int,
    onBabystep: (Double) -> Unit,
    onFan: (Int) -> Unit
) {
    Card(
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Z Babystepping & Part Fan", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(-0.05, -0.01, 0.01, 0.05).forEach { d ->
                    val label = if (d > 0) "+${String.format(Locale.US, "%.2f", d)}" else String.format(Locale.US, "%.2f", d)
                    OutlinedButton(
                        onClick = { onBabystep(d) },
                        enabled = enabled,
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text("${label}mm", fontSize = 12.sp, color = TextPrimary)
                    }
                }
            }
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf(0, 25, 50, 75, 100).forEach { pct ->
                    ChoiceChipBtn(if (pct == 0) "Fan Off" else "$pct%", fanPercent == pct, enabled) { onFan(pct) }
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ConsoleTab(
    modifier: Modifier,
    enabled: Boolean,
    clearEnabled: Boolean,
    lines: List<ConsoleLine>,
    gcodeDraft: String,
    onDraftChange: (String) -> Unit,
    onSend: (String) -> Unit,
    onClear: () -> Unit
) {
    Card(
        modifier = modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp).fillMaxSize(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                listOf("M105", "M114", "M115", "M503").forEach { cmd ->
                    OutlinedButton(
                        onClick = { onSend(cmd) },
                        enabled = enabled,
                        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Text(cmd, fontSize = 12.sp, color = TextPrimary)
                    }
                }
                OutlinedButton(
                    onClick = onClear,
                    enabled = clearEnabled,
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("Clear", fontSize = 12.sp, color = TextMuted)
                }
            }

            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                OutlinedTextField(
                    value = gcodeDraft,
                    onValueChange = onDraftChange,
                    singleLine = true,
                    enabled = enabled,
                    modifier = Modifier.weight(1f),
                    label = { Text("Marlin G-code (e.g. G28, M105)", fontSize = 11.sp) }
                )
                Button(
                    onClick = { onSend(gcodeDraft) },
                    enabled = enabled,
                    colors = ButtonDefaults.buttonColors(containerColor = AccentCyan),
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text("Send", fontSize = 12.sp, fontWeight = FontWeight.Bold)
                }
            }

            LazyColumn(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .background(WellDark, RoundedCornerShape(8.dp))
                    .padding(10.dp),
                contentPadding = PaddingValues(bottom = 64.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp)
            ) {
                items(lines.asReversed()) { line ->
                    val prefix = when (line.dir) {
                        "tx" -> ">> "
                        "sys" -> "** "
                        else -> "<< "
                    }
                    val color = when (line.dir) {
                        "tx" -> AccentCyanLight
                        "sys" -> Color(0xFFFBBF24)
                        else -> Color(0xFF86EFAC)
                    }
                    Text(
                        text = "$prefix${line.text}",
                        fontSize = 12.sp,
                        fontFamily = FontFamily.Monospace,
                        color = color
                    )
                }
            }
        }
    }
}

private fun formatEasternTime(iso: String): String {
    if (iso.isBlank()) return ""
    return try {
        val odt = java.time.OffsetDateTime.parse(iso)
        val zdt = odt.atZoneSameInstant(java.time.ZoneId.of("America/New_York"))
        java.time.format.DateTimeFormatter.ofPattern("MMM d, h:mm a", Locale.US).format(zdt) + " ET"
    } catch (_: Exception) {
        try {
            val inst = java.time.Instant.parse(iso)
            val zdt = inst.atZone(java.time.ZoneId.of("America/New_York"))
            java.time.format.DateTimeFormatter.ofPattern("MMM d, h:mm a", Locale.US).format(zdt) + " ET"
        } catch (_: Exception) {
            iso
        }
    }
}

private fun parseEpochMillis(iso: String): Long {
    return try {
        java.time.OffsetDateTime.parse(iso).toInstant().toEpochMilli()
    } catch (_: Exception) {
        try {
            java.time.Instant.parse(iso).toEpochMilli()
        } catch (_: Exception) {
            0L
        }
    }
}

private val reFilenameDur = Regex("""(?:_|-)((?:\d+d)?(?:\d+h)?(?:\d+m)?(?:\d+s)?)(?:_|\.)""", RegexOption.IGNORE_CASE)
private val reDurPart = Regex("""(\d+)([dhms])""", RegexOption.IGNORE_CASE)

private fun estPrintSeconds(rec: UploadRecord): Double {
    if (rec.estTimeSec > 0.0) return rec.estTimeSec
    val m = reFilenameDur.find(rec.sentName) ?: return 0.0
    val token = m.groupValues[1]
    if (token.isEmpty()) return 0.0
    var sec = 0.0
    for (part in reDurPart.findAll(token)) {
        val v = part.groupValues[1].toDoubleOrNull() ?: continue
        when (part.groupValues[2].lowercase(Locale.US)) {
            "d" -> sec += v * 86400.0
            "h" -> sec += v * 3600.0
            "m" -> sec += v * 60.0
            "s" -> sec += v
        }
    }
    return sec
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun HistoryTab(
    modifier: Modifier,
    state: BridgeState?,
    busy: Boolean,
    onToggleTransform: () -> Unit,
    onToggleUnique: () -> Unit,
    onClearHistory: () -> Unit,
    onTogglePrinted: (UploadRecord) -> Unit,
    onRemoveHistory: (UploadRecord) -> Unit
) {
    var armedRemoveKey by remember { mutableStateOf<String?>(null) }
    var armedClearAll by remember { mutableStateOf(false) }
    var sortMode by remember { mutableStateOf("recent") } // "recent" | "name" | "unprinted"
    var sortReverse by remember { mutableStateOf(false) }
    LaunchedEffect(armedRemoveKey) {
        if (armedRemoveKey != null) {
            delay(4_000)
            armedRemoveKey = null
        }
    }
    LaunchedEffect(armedClearAll) {
        if (armedClearAll) {
            delay(4_000)
            armedClearAll = false
        }
    }
    val sortedHistory = remember(state?.history, sortMode, sortReverse) {
        val raw = state?.history ?: emptyList()
        val ordered = when (sortMode) {
            "name" -> raw.sortedBy { it.sentName.lowercase(Locale.US) }
            "time" -> raw.sortedWith(
                compareBy<UploadRecord> {
                    val t = estPrintSeconds(it)
                    if (t > 0.0) t else Double.MAX_VALUE
                }.thenByDescending { parseEpochMillis(it.timestamp) }
            )
            "unprinted" -> raw.sortedWith(
                compareBy<UploadRecord> { if (it.printed) 1 else 0 }
                    .thenByDescending { parseEpochMillis(it.timestamp) }
            )
            else -> raw.sortedByDescending { parseEpochMillis(it.timestamp) }
        }
        if (sortReverse) ordered.reversed() else ordered
    }
    Card(
        modifier = modifier.fillMaxWidth(),
        colors = CardDefaults.cardColors(containerColor = CardDark),
        border = BorderStroke(1.dp, BorderSlate),
        shape = RoundedCornerShape(12.dp)
    ) {
        Column(modifier = Modifier.padding(12.dp).fillMaxSize(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.fillMaxWidth()) {
                ChoiceChipBtn(
                    "Auto-Transform: ${if (state?.autoTransform == true) "ON" else "OFF"}",
                    state?.autoTransform == true,
                    !busy
                ) { onToggleTransform() }
                ChoiceChipBtn(
                    "Unique Names: ${if (state?.uniqueNames == true) "ON" else "OFF"}",
                    state?.uniqueNames == true,
                    !busy
                ) { onToggleUnique() }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Text("Upload History (${state?.history?.size ?: 0})", fontSize = 15.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                Button(
                    onClick = {
                        if (armedClearAll) {
                            armedClearAll = false
                            onClearHistory()
                        } else {
                            armedClearAll = true
                        }
                    },
                    enabled = !busy && (state?.history?.isNotEmpty() == true),
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (armedClearAll) AccentRed else Color(0xFF2A1215),
                        contentColor = if (armedClearAll) Color.White else Color(0xFFFCA5A5)
                    ),
                    border = BorderStroke(1.dp, if (armedClearAll) Color(0xFFF87171) else AccentRedDim),
                    contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                    shape = RoundedCornerShape(6.dp)
                ) {
                    Text(
                        if (armedClearAll) "Confirm Clear All?" else "Clear History",
                        fontSize = 12.sp,
                        fontWeight = FontWeight.SemiBold
                    )
                }
            }

            FlowRow(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                Text("Sort:", fontSize = 12.sp, color = TextMuted, modifier = Modifier.align(Alignment.CenterVertically))
                ChoiceChipBtn("Recent", sortMode == "recent") { sortMode = "recent" }
                ChoiceChipBtn("Name", sortMode == "name") { sortMode = "name" }
                ChoiceChipBtn("Print Time", sortMode == "time") { sortMode = "time" }
                ChoiceChipBtn("Unprinted", sortMode == "unprinted") { sortMode = "unprinted" }
                ChoiceChipBtn("⇅ Reverse", sortReverse) { sortReverse = !sortReverse }
            }

            LazyColumn(
                modifier = Modifier.weight(1f),
                contentPadding = PaddingValues(bottom = 64.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                items(sortedHistory, key = { it.timestamp + "|" + it.sentName }) { rec ->
                    val recKey = rec.timestamp + "|" + rec.sentName
                    val isArmed = armedRemoveKey == recKey
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .background(BgDark, RoundedCornerShape(8.dp))
                            .padding(10.dp)
                    ) {
                        Text(rec.sentName, fontSize = 13.sp, fontWeight = FontWeight.Bold, color = TextPrimary)
                        Spacer(Modifier.height(2.dp))
                        val profileNote = rec.profile.trim().takeIf { it.isNotEmpty() }?.let { " · $it" } ?: ""
                        val respNote = rec.response.trim().takeIf {
                            it.isNotEmpty() && !it.equals("Upload successfully", ignoreCase = true)
                        }?.let { " · $it" } ?: ""
                        Text(
                            "Uploaded ${formatEasternTime(rec.timestamp)}$profileNote · ${rec.material} · Nozzle ${rec.nozzleTemp}°C · Bed ${rec.bedTemp}°C · Z ${String.format(Locale.US, "%.1f..%.1f", rec.minZ, rec.maxZ)}mm$respNote",
                            fontSize = 11.sp,
                            color = TextMuted
                        )
                        Spacer(Modifier.height(6.dp))
                        Row(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            val pStatus = rec.printStatus.ifBlank { if (rec.printed) "printed" else "" }
                            Button(
                                onClick = { onTogglePrinted(rec) },
                                enabled = !busy,
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = when (pStatus) {
                                        "printing" -> AccentCyan
                                        "printed" -> AccentGreen
                                        else -> Color.Black
                                    },
                                    contentColor = if (pStatus.isNotEmpty()) Color.White else TextMuted
                                ),
                                border = BorderStroke(
                                    1.dp,
                                    when (pStatus) {
                                        "printing" -> AccentCyanLight
                                        "printed" -> Color(0xFF34D399)
                                        else -> BorderSlate
                                    }
                                ),
                                contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                                shape = RoundedCornerShape(6.dp)
                            ) {
                                Text(
                                    when (pStatus) {
                                        "printing" -> "▶ Printing"
                                        "printed" -> "✓ Printed"
                                        else -> "Printed"
                                    },
                                    fontSize = 12.sp,
                                    fontWeight = FontWeight.SemiBold
                                )
                            }
                            Button(
                                onClick = {
                                    if (isArmed) {
                                        armedRemoveKey = null
                                        onRemoveHistory(rec)
                                    } else {
                                        armedRemoveKey = recKey
                                    }
                                },
                                enabled = !busy,
                                colors = ButtonDefaults.buttonColors(
                                    containerColor = if (isArmed) AccentRed else Color(0xFF2A1215),
                                    contentColor = if (isArmed) Color.White else Color(0xFFFCA5A5)
                                ),
                                border = BorderStroke(1.dp, if (isArmed) Color(0xFFF87171) else AccentRedDim),
                                contentPadding = PaddingValues(horizontal = 10.dp, vertical = 4.dp),
                                shape = RoundedCornerShape(6.dp)
                            ) {
                                Text(if (isArmed) "Confirm?" else "Remove", fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ChoiceChipBtn(label: String, selected: Boolean, enabled: Boolean = true, onClick: () -> Unit) {
    Button(
        onClick = onClick,
        enabled = enabled,
        colors = ButtonDefaults.buttonColors(
            containerColor = if (selected) AccentCyan else BgDark,
            contentColor = if (selected) Color.White else TextMuted
        ),
        border = BorderStroke(1.dp, if (selected) AccentCyanLight else BorderSlate),
        contentPadding = PaddingValues(horizontal = 10.dp, vertical = 6.dp),
        shape = RoundedCornerShape(8.dp)
    ) {
        Text(label, fontSize = 12.sp, fontWeight = FontWeight.SemiBold)
    }
}
