package live

import (
	"fmt"
	"log"
	"sync"
	"time"

	"echo-assistant/internal/netx"
)

// Stalls: GPT Live's audio stopped in the middle of speech for longer than audioStall and the
// speaker ran dry. 04.12.2026 an Echo said one word every 2-3 s after ten minutes of a
// conversation (30 underruns), and the log could not tell the network from the server. The log
// line says how long, the Wi-Fi signal, and how many TCP segments the system sent again
// meanwhile: retransmissions point to the link, none to the server.
type stallWatch struct {
	mu        sync.Mutex
	at        time.Time // the last audio packet
	loud      bool      // it was speech, not GPT Live's streamed silence
	retrans   int64     // the system's TCP retransmissions, read at most once a second
	retransOK bool
	retransAt time.Time
	count     int // in this conversation
	total     time.Duration
}

// stallMax: a longer gap is a new answer (a tool ran), no stall.
const stallMax = 30 * time.Second

// packet: an audio packet arrived at now; dry: the speaker had nothing left to play.
func (w *stallWatch) packet(now time.Time, loud, dry bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if gap := now.Sub(w.at); !w.at.IsZero() && w.loud && dry && gap >= audioStall && gap < stallMax {
		w.count++
		w.total += gap
		msg := fmt.Sprintf("[Stall] GPT Live's audio stopped %.1f s in the middle of speech", gap.Seconds())
		if r, ok := netx.TCPRetrans(); ok && w.retransOK {
			msg += fmt.Sprintf(", TCP retransmissions meanwhile %d", r-w.retrans)
		}
		if dbm, ok := netx.WifiSignal(); ok {
			msg += fmt.Sprintf(", Wi-Fi %d dBm", dbm)
		}
		log.Print(msg)
		w.retransAt = time.Time{} // read again now
	}
	if now.Sub(w.retransAt) >= time.Second {
		w.retrans, w.retransOK = netx.TCPRetrans()
		w.retransAt = now
	}
	w.at, w.loud = now, loud
}

// idle: the answer is over (Realtime's response.done); the next packet starts a new one.
func (w *stallWatch) idle() {
	w.mu.Lock()
	w.at = time.Time{}
	w.mu.Unlock()
}

// reset for a new conversation.
func (w *stallWatch) reset() {
	w.mu.Lock()
	w.at, w.count, w.total = time.Time{}, 0, 0
	w.mu.Unlock()
}

// summary: the stalls of this conversation and their length together.
func (w *stallWatch) summary() (int, time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.count, w.total
}
