package crypto

import (
	"bytes"
	"testing"
)

func TestSealer(t *testing.T) {
	oldKey, newKey := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	old, err := NewSealer(oldKey)
	if err != nil {
		t.Fatal(err)
	}
	sealed := old.Seal([]byte("secret"), "row-1")
	if got, err := old.Open(sealed, "row-1"); err != nil || string(got) != "secret" {
		t.Fatalf("round trip: %q, %v", got, err)
	}
	if bytes.Equal(sealed, old.Seal([]byte("secret"), "row-1")) {
		t.Fatal("nonce was reused")
	}
	if _, err := old.Open(sealed, "row-2"); err == nil {
		t.Fatal("opened under the wrong context")
	}
	for i := range sealed {
		bad := bytes.Clone(sealed)
		bad[i] ^= 1
		if _, err := old.Open(bad, "row-1"); err == nil {
			t.Fatalf("accepted a flipped bit in byte %d", i)
		}
	}
	for n := range sealed {
		if _, err := old.Open(sealed[:n], "row-1"); err == nil {
			t.Fatalf("accepted a value truncated to %d bytes", n)
		}
	}

	rotated, _ := NewSealer(newKey, oldKey)
	if got, err := rotated.Open(sealed, "row-1"); err != nil || string(got) != "secret" {
		t.Fatalf("after rotation: %q, %v", got, err)
	}
	if !rotated.NeedsReseal(sealed) || rotated.NeedsReseal(rotated.Seal(nil, "")) {
		t.Fatal("NeedsReseal is wrong")
	}
	if fresh, _ := NewSealer(newKey); fresh != nil {
		if _, err := fresh.Open(sealed, "row-1"); err == nil {
			t.Fatal("opened with an unknown key")
		}
	}
	if _, err := NewSealer([]byte("short")); err == nil {
		t.Fatal("accepted a short key")
	}
}
