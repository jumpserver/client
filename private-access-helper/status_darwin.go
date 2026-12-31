package main

import (
	"bytes"
	"errors"
	"strconv"
)

// WireGuard's UAPI also includes keys. Return only the three counters for
// our single pinned peer. Never forward the UAPI buffer or log its contents.
type counters struct {
	Handshake uint64 `json:"handshake"`
	RX        uint64 `json:"rx"`
	TX        uint64 `json:"tx"`
}

func readCounters(data []byte) (counters, error) {
	var result counters
	var seen int
	for line := range bytes.SplitSeq(data, []byte{'\n'}) {
		key, value, ok := bytes.Cut(line, []byte{'='})
		if !ok {
			continue
		}
		var dst *uint64
		var bit int
		switch string(key) {
		case "last_handshake_time_sec":
			dst, bit = &result.Handshake, 1
		case "rx_bytes":
			dst, bit = &result.RX, 2
		case "tx_bytes":
			dst, bit = &result.TX, 4
		default:
			continue
		}
		n, err := strconv.ParseUint(string(value), 10, 64)
		if err != nil || seen&bit != 0 {
			return counters{}, errors.New("invalid tunnel counters")
		}
		*dst = n
		seen |= bit
	}
	if seen != 7 {
		return counters{}, errors.New("missing tunnel counters")
	}
	return result, nil
}
