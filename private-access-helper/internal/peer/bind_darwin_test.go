package peer

import "testing"

func TestUplink(t *testing.T) {
	dev, err := uplink([]byte("default link#27 UCSg utun4\ndefault 192.168.200.1 UGScIg en1\n"))
	if err != nil || dev != "en1" {
		t.Fatal(dev, err)
	}
	if _, err := uplink([]byte("default link#27 UCSg utun4")); err == nil {
		t.Fatal("should refuse")
	}
}
