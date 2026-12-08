package main

// Automatic IVI printer discovery.
//
// The IVI gets its address from DHCP, so after a power cycle it can come back
// on a different IP than the one passed to --printer. The printer's Wi-Fi
// module runs a tiny kore HTTP server on port 8080 (see PROTOCOL.md); there is
// no mDNS, no SSDP reply, and the USB serial port only reaches the Marlin MCU
// (Marlin V1.3.0-alpha with no networking: M552/M554 return a bare "ok"), so
// the Marlin board cannot report the Linux touchscreen board's IP.
//
// The reliable recovery is to look for the printer on the local IPv4 LAN:
// probe TCP :8080 across the /24 the configured address lived on (falling back
// to the host's physical LAN subnets), and identify the IVI by its
// /api/v1/status response plus kore's response headers and Wi-Fi MAC OUI.

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultIVIPort    = "8080"
	maxScanHosts      = 1024
	probeWorkers      = 64
	probeTimeout      = 900 * time.Millisecond
	discoveryTimeout  = 20 * time.Second
	discoverMinTries  = 5 * time.Second
	backgroundMinScan = 60 * time.Second
	iviWiFiMACPrefix  = "8c:f7:10" // AMPAK AP6212/AP6255 Wi-Fi module
	iviDiscoveryAgent = "ivi-bridge-discovery/1"
)

// iviKnownStates are the status strings the IVI's kore server is known to emit.
var iviKnownStates = map[string]bool{
	"IDLE":      true,
	"PRINTING":  true,
	"RUNNING":   true,
	"PAUSED":    true,
	"PAUSE":     true,
	"FINISHED":  true,
	"COMPLETED": true,
	"BUSY":      true,
}

// discoverPrinter searches the local LAN for the IVI's HTTP server. configured
// is the currently configured "host:port" (or a full URL); only its port and
// subnet are used. It returns "host:port" without a scheme.
func discoverPrinter(ctx context.Context, configured string) (string, error) {
	port, oldIP := parsePrinterAddr(configured)
	hosts, networks, err := printerScanHosts(oldIP)
	if err != nil {
		return "", err
	}
	if len(hosts) == 0 {
		return "", errors.New("no IPv4 LAN subnets available to scan")
	}

	ctx, cancel := context.WithTimeout(ctx, discoveryTimeout)
	defer cancel()

	log.Printf("[discover] looking for IVI on %s (TCP :%s, %d addresses)", networks, port, len(hosts))

	type hit struct {
		host  string
		score int
	}
	results := make(chan hit, len(hosts))
	sem := make(chan struct{}, probeWorkers)
	client := &http.Client{
		Timeout: probeTimeout,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
	defer client.CloseIdleConnections()
	var wg sync.WaitGroup
	for _, h := range hosts {
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			target := net.JoinHostPort(h, port)
			if score := probeIVI(ctx, client, target, probeTimeout); score > 0 {
				results <- hit{host: target, score: score}
			}
		}(h)
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	best, bestScore := "", 0
	for r := range results {
		if r.score > bestScore {
			best, bestScore = r.host, r.score
		}
	}
	if best == "" {
		if err := ctx.Err(); err != nil {
			return "", fmt.Errorf("printer scan cancelled: %w", err)
		}
		return "", fmt.Errorf("no IVI printer answered on TCP :%s on %s", port, networks)
	}
	log.Printf("[discover] found IVI at %s (confidence %d)", best, bestScore)
	return best, nil
}

// probeIVI returns a confidence score for host ("ip:port") being an IVI, or 0
// if it is not. A bare JSON {"status":...} response is required; at least one
// additional kore/network fingerprint must also match. A matching Wi-Fi MAC
// OUI in the ARP table is the strongest signal.
func probeIVI(ctx context.Context, client *http.Client, host string, timeout time.Duration) int {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/api/v1/status", nil)
	if err != nil {
		return 0
	}
	req.Header.Set("User-Agent", iviDiscoveryAgent)

	resp, err := client.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))

	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return 0
	}
	status, ok := doc["status"].(string)
	if !ok || strings.TrimSpace(status) == "" {
		return 0
	}

	score := 0
	if strings.EqualFold(resp.Header.Get("Access-Control-Allow-Origin"), "*") {
		score += 2
	}
	if resp.Header.Get("Strict-Transport-Security") != "" {
		score += 2
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Server")), "kore") {
		score += 2
	}
	if iviKnownStates[strings.ToUpper(strings.TrimSpace(status))] {
		score += 2
	}
	if mac := arpMACFor(host); strings.HasPrefix(mac, iviWiFiMACPrefix) {
		score += 8
	}
	if score < 2 {
		return 0
	}
	return score
}

// parsePrinterAddr splits the configured printer address into a port and an
// IPv4 address (nil when unset or not an IP).
func parsePrinterAddr(configured string) (port string, ip net.IP) {
	port = defaultIVIPort
	s := strings.TrimSpace(configured)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimRight(s, "/")
	if h, p, err := net.SplitHostPort(s); err == nil {
		if p != "" {
			port = p
		}
		s = h
	}
	return port, net.ParseIP(s).To4()
}

type lanAddr struct {
	name string
	ip   net.IP
	mask net.IPMask
	net  *net.IPNet
}

// localLANAddrs returns private IPv4 addresses on physical-looking interfaces,
// ignoring loopback, container bridges and VPN/tunnel devices.
func localLANAddrs() []lanAddr {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []lanAddr
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		if isVirtualInterface(ifi.Name) {
			continue
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || !isPrivateIPv4(ip4) {
				continue
			}
			out = append(out, lanAddr{name: ifi.Name, ip: ip4, mask: ipnet.Mask, net: ipnet})
		}
	}
	return out
}

func isVirtualInterface(name string) bool {
	for _, p := range []string{
		"lo", "docker", "br-", "virbr", "veth", "tailscale", "utun",
		"tun", "tap", "wg", "zt", "cni", "flannel", "kube",
	} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

func isPrivateIPv4(ip net.IP) bool {
	ip = ip.To4()
	if ip == nil {
		return false
	}
	switch {
	case ip[0] == 10:
		return true
	case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
		return true
	case ip[0] == 192 && ip[1] == 168:
		return true
	}
	return false
}

// scanNetwork clamps a subnet to at most a /24 around ip, so a host on a /16
// (or a VPN /8) never turns into a 65k-address sweep. Subnets narrower than
// /24 are kept as-is.
func scanNetwork(ip net.IP, mask net.IPMask) *net.IPNet {
	ones, bits := mask.Size()
	if bits != 32 || ones >= 31 {
		return nil
	}
	if ones <= 24 {
		ip = ip.Mask(net.CIDRMask(24, 32))
		mask = net.CIDRMask(24, 32)
	}
	return &net.IPNet{IP: ip.Mask(mask), Mask: mask}
}

// printerScanHosts returns the candidate addresses and a human-readable
// description of the subnets being scanned.
func printerScanHosts(oldIP net.IP) ([]string, string, error) {
	local := localLANAddrs()
	if len(local) == 0 {
		return nil, "", errors.New("no private IPv4 LAN interface found")
	}

	exclude := make(map[string]bool, len(local))
	for _, a := range local {
		exclude[a.ip.String()] = true
	}

	var nets []*net.IPNet
	if oldIP != nil {
		for _, a := range local {
			if a.net.Contains(oldIP) {
				if n := scanNetwork(a.ip, a.mask); n != nil {
					nets = append(nets, n)
				}
				break
			}
		}
		if len(nets) == 0 && isPrivateIPv4(oldIP) {
			if n := scanNetwork(oldIP, net.CIDRMask(24, 32)); n != nil {
				nets = append(nets, n)
			}
		}
	}
	if len(nets) == 0 {
		for _, a := range local {
			if n := scanNetwork(a.ip, a.mask); n != nil {
				nets = append(nets, n)
			}
		}
	}

	seenNet := make(map[string]bool)
	seenHost := make(map[string]bool)
	var hosts []string
	var names []string
	for _, n := range nets {
		key := n.String()
		if seenNet[key] {
			continue
		}
		seenNet[key] = true
		names = append(names, key)
		for _, h := range hostsInSubnet(n) {
			if exclude[h] || seenHost[h] {
				continue
			}
			seenHost[h] = true
			hosts = append(hosts, h)
			if len(hosts) >= maxScanHosts {
				break
			}
		}
	}
	sort.Strings(names)
	return hosts, strings.Join(names, ", "), nil
}

func hostsInSubnet(n *net.IPNet) []string {
	ip := n.IP.To4()
	if ip == nil {
		return nil
	}
	ones, bits := n.Mask.Size()
	if bits != 32 || ones >= 31 {
		return nil
	}
	size := uint32(1) << (32 - ones)
	if size > maxScanHosts+2 {
		return nil
	}
	base := binary.BigEndian.Uint32(ip)
	var out []string
	for i := uint32(1); i+1 < size; i++ {
		b := make(net.IP, 4)
		binary.BigEndian.PutUint32(b, base+i)
		out = append(out, b.String())
	}
	return out
}

// arpMACFor returns the lower-case MAC address currently in the ARP table for
// an "ip:port" (or bare IP), or "" when unavailable. Linux only; other
// platforms simply get no MAC bonus.
func arpMACFor(host string) string {
	ip := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		ip = h
	}
	f, err := os.Open("/proc/net/arp")
	if err != nil {
		return ""
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Scan() // header
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 {
			continue
		}
		if fields[0] == ip {
			mac := strings.ToLower(fields[3])
			if mac == "00:00:00:00:00:00" {
				return ""
			}
			return mac
		}
	}
	return ""
}
