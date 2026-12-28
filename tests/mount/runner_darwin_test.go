package mount

import (
	"encoding/binary"
	"testing"
)

func TestDarwinNFS4Credentials(t *testing.T) {
	h := localNFSHandler{uid: 501}
	cred := make([]byte, 24)
	binary.BigEndian.PutUint32(cred[4:], 3)
	for _, uid := range []uint32{0, 501, 502} {
		binary.BigEndian.PutUint32(cred[12:], uid)
		if h.AllowNFS4(1, cred) != (uid != 502) {
			t.Fatalf("uid %d", uid)
		}
	}
	if h.AllowNFS4(0, nil) || h.AllowNFS4(1, cred[:18]) {
		t.Fatal("accepted invalid credentials")
	}
	binary.BigEndian.PutUint32(cred[4:], 0xffffffff)
	if h.AllowNFS4(1, cred) {
		t.Fatal("accepted excessive name length")
	}
}
func TestDarwinDriver(t *testing.T) {
	if err := CheckDriver(); err != nil {
		t.Fatal(err)
	}
}
