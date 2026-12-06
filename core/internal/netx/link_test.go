package netx

import "testing"

func TestParseWireless(t *testing.T) {
	text := "Inter-| sta-|   Quality        |   Discarded packets               | Missed | WE\n" +
		" face | tus | link level noise |  nwid  crypt   frag  retry   misc | beacon | 22\n" +
		" wlan0: 0000   54.  -56.  -256        0      0      0      0      0        0\n"
	if got, ok := ParseWireless(text); !ok || got != -56 {
		t.Fatalf("%d %v", got, ok)
	}
	// the Echo Dot 2's driver: the level as an unsigned byte; p2p0 without a link is skipped
	dot := "  p2p0: 0000    0     0     0        0      0      0      0      0        0\n" +
		" wlan0: 0000    0   199     0        0      0      0      0      0        0\n"
	if got, ok := ParseWireless(dot); !ok || got != -57 {
		t.Fatalf("dot: %d %v", got, ok)
	}
	if _, ok := ParseWireless(""); ok {
		t.Fatal("no wireless")
	}
}

func TestParseRetrans(t *testing.T) {
	text := "Ip: Forwarding DefaultTTL\nIp: 2 64\n" +
		"Tcp: RtoAlgorithm RtoMin RtoMax MaxConn ActiveOpens PassiveOpens AttemptFails EstabResets CurrEstab InSegs OutSegs RetransSegs InErrs OutRsts\n" +
		"Tcp: 1 200 120000 -1 5821 120 33 210 9 912345 887766 4321 0 512\n" +
		"Udp: InDatagrams NoPorts\nUdp: 10 2\n"
	if got, ok := parseRetrans(text); !ok || got != 4321 {
		t.Fatalf("%d %v", got, ok)
	}
	if _, ok := parseRetrans("Udp: InDatagrams\nUdp: 10\n"); ok {
		t.Fatal("no Tcp line")
	}
}
