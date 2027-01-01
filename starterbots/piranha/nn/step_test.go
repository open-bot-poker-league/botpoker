package nn

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"math/rand/v2"
	"testing"
)

// randomNet is a net with small random weights, so that every legal entry
// has its own probability.
func randomNet(t *testing.T, seed uint64) *Net {
	t.Helper()
	data := make([]byte, Size)
	copy(data, WeightsMagic)
	r := rand.New(rand.NewPCG(seed, 1))
	for i := len(WeightsMagic); i+4 <= len(data); i += 4 {
		bits := math.Float32bits(float32(r.NormFloat64() * 0.05))
		data[i], data[i+1], data[i+2], data[i+3] = byte(bits), byte(bits>>8), byte(bits>>16), byte(bits>>24)
	}
	n, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Step draws what Decide plays, and its LogProb is the masked softmax's.
func TestStep(t *testing.T) {
	n := randomNet(t, 1)
	s := flopState(t)
	b := New(n)
	for _, u := range []float64{0, 0.1, 0.5, 0.9, 0.999} {
		var st Step
		n.Step(s, u, &st)
		if got := b.Decide(s, rand.New(constant(u))); got != st.Action {
			t.Fatalf("u %v: Decide %v, Step %v", u, got, st.Action)
		}
		if !st.Mask.Has(st.Entry) {
			t.Fatalf("u %v: entry %d is not legal (%b)", u, st.Entry, st.Mask)
		}
		if math.Abs(LogProb(&st.Logits, st.Mask, st.Entry)-st.LogP) != 0 {
			t.Fatalf("u %v: LogP %v", u, st.LogP)
		}
	}
	var st Step
	n.Step(s, 0.5, &st)
	sum := 0.0
	for i := range NActions {
		lp := LogProb(&st.Logits, st.Mask, i)
		if !st.Mask.Has(i) {
			if !math.IsInf(lp, -1) {
				t.Fatalf("illegal entry %d has log probability %v", i, lp)
			}
			continue
		}
		sum += math.Exp(lp)
	}
	if math.Abs(sum-1) > 1e-12 {
		t.Fatalf("legal probabilities sum to %v", sum)
	}
}

// constant is a random source whose Float64 is always u.
type constant float64

func (c constant) Uint64() uint64 { return uint64(float64(c) * (1 << 53)) }

// Parse takes weights of any content; Load also wants their sha256.
func TestParse(t *testing.T) {
	data := make([]byte, Size)
	copy(data, WeightsMagic)
	data[len(data)-1] = 7
	if _, err := Parse(data); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(data, "00"); err == nil {
		t.Fatal("Load took weights whose sha256 it was not given")
	}
	sum := sha256.Sum256(data)
	if _, err := Load(data, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse(data[:Size-1]); err == nil {
		t.Fatal("Parse took a short file")
	}
	bad := append([]byte("OBGLNN01"), data[8:]...)
	if _, err := Parse(bad); err == nil {
		t.Fatal("Parse took another magic")
	}
}
