package main

import (
	"bytes"
	"encoding/json"
	"testing"

	"golang.zx2c4.com/wireguard/conn/bindtest"
	"golang.zx2c4.com/wireguard/device"
	"golang.zx2c4.com/wireguard/tun/tuntest"
)

func TestWireGuardStatusWithoutSystemRoutes(t *testing.T) {
	bind := bindtest.NewChannelBinds()[0]
	d := device.NewDevice(tuntest.NewChannelTUN().TUN(), bind, device.NewLogger(device.LogLevelSilent, ""))
	defer d.Close()
	if _, err := d.NewPeer(device.NoisePublicKey{9}); err != nil {
		t.Fatal(err)
	}
	var raw bytes.Buffer
	if err := d.IpcGetOperation(&raw); err != nil {
		t.Fatal(err)
	}
	defer clear(raw.Bytes())
	stats, err := readCounters(raw.Bytes())
	if err != nil || stats != (counters{}) {
		t.Fatalf("unexpected idle peer counters: %+v, %v", stats, err)
	}
}

func TestTunnelCountersOnly(t *testing.T) {
	raw := "private_key=secret\npublic_key=server\npreshared_key=secret\nendpoint=127.0.0.1:123\nlast_handshake_time_sec=21\nrx_bytes=45000000\ntx_bytes=234\n"
	stats, err := readCounters([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(stats)
	if err != nil || string(body) != `{"handshake":21,"rx":45000000,"tx":234}` {
		t.Fatal("unexpected telemetry fields")
	}
	for _, bad := range []string{"", "rx_bytes=2\n", raw + "tx_bytes=3\n", "tx_bytes=-1\nrx_bytes=1\nlast_handshake_time_sec=1\n"} {
		if _, err := readCounters([]byte(bad)); err == nil {
			t.Fatal("accepted incomplete or ambiguous stats")
		}
	}
}
