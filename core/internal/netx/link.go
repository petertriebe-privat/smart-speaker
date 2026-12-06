package netx

import (
	"os"
	"strconv"
	"strings"
)

// The link's state for diagnosis: a stalled conversation is told apart from a slow server by the
// Wi-Fi signal and by TCP retransmissions while it stalled (04.12.2026: an Echo at -83 dBm spoke
// one word every 2-3 s after ten minutes of a conversation, and nothing in the log said why).

// WifiSignal: the Wi-Fi signal in dBm from /proc/net/wireless; false without Wi-Fi or the file
// (the Android devices).
func WifiSignal() (int, bool) {
	data, err := os.ReadFile("/proc/net/wireless")
	if err != nil {
		return 0, false
	}
	return ParseWireless(string(data))
}

// ParseWireless reads the first interface with a level: "wlan0: 0000   54.  -56.  -256 ...".
func ParseWireless(text string) (int, bool) {
	for _, line := range strings.Split(text, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || strings.Contains(name, "|") {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 3 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSuffix(f[2], "."), 64)
		if err == nil && v > 0 {
			v -= 256 // the 8-bit form of older drivers: the Dot's 199 is -57 dBm
		}
		if err == nil && v < 0 && v > -120 {
			return int(v), true
		}
	}
	return 0, false
}

// TCPRetrans: TCP segments the system sent again since it started (/proc/net/snmp,
// RetransSegs); false where the file is not readable.
func TCPRetrans() (int64, bool) {
	data, err := os.ReadFile("/proc/net/snmp")
	if err != nil {
		return 0, false
	}
	return parseRetrans(string(data))
}

// parseRetrans: /proc/net/snmp has a header line "Tcp: ... RetransSegs ..." and a value line.
func parseRetrans(text string) (int64, bool) {
	var head []string
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 || f[0] != "Tcp:" {
			continue
		}
		if head == nil {
			head = f
			continue
		}
		for i, name := range head {
			if name == "RetransSegs" && i < len(f) {
				v, err := strconv.ParseInt(f[i], 10, 64)
				return v, err == nil
			}
		}
		return 0, false
	}
	return 0, false
}
