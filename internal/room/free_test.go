package room

import "testing"

// Whatever this computer is, it says something that can be.
func TestRead(t *testing.T) {
	m, err := Read()
	if err != nil {
		t.Fatal(err)
	}
	if m.Total < 256<<20 || m.Free == 0 || m.Free > m.Total {
		t.Errorf("%d MiB free of %d", m.Free>>20, m.Total>>20)
	}
	t.Logf("%d MiB free of %d, pressed %v", m.Free>>20, m.Total>>20, m.Pressed)
}
