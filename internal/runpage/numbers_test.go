package runpage

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/figures"
	"github.com/open-bot-poker-league/botpoker/internal/scores"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// The page rounds a number as Go does, so that it is the same there and in the
// run's text, and shows the same ±.
func TestThePagesNumbers(t *testing.T) {
	testtier.Release(t)
	xs := []float64{0, 1e-7, 9.99e-7, 1e-6, 0.04, 0.049999999999999996, 0.05, 0.15, 0.25, 0.35, 0.5, 0.75, 1.1499999999999999, 1.15, 1.5, 2.5,
		0.125, 0.375, 2.675, 9.95, 99.95, 99.75, 999.95, 999.75}
	r := rand.New(rand.NewPCG(5, 6))
	for range 3000 {
		xs = append(xs, r.Float64()*900, float64(r.IntN(7000))/8, float64(r.IntN(90000))/100)
	}
	for _, x := range xs {
		xs = append(xs, -x)
	}
	var want []string
	for _, x := range xs {
		s := fmt.Sprint(x)
		for d := range 3 {
			s += " " + strings.TrimPrefix(fmt.Sprintf("%.*f", d, x), "-")
		}
		signed := fmt.Sprintf("%+.1f", x)
		if !strings.ContainsAny(signed, "123456789") {
			signed = "0.0"
		}
		s += " " + strings.Replace(signed, "-", "−", 1) + " "
		if x >= 0 { // a ± is never less
			s += scores.PlusMinus(x)
		}
		want = append(want, s)
	}
	list, err := json.Marshal(xs)
	if err != nil {
		t.Fatal(err)
	}
	names, err := json.Marshal(func() (out []string) {
		for _, x := range xs {
			out = append(out, fmt.Sprint(x))
		}
		return out
	}())
	if err != nil {
		t.Fatal(err)
	}
	text := inThePage(t, `const names = `+string(names)+`; return `+string(list)+`.map((x, i) => [names[i], fixed(x, 0), fixed(x, 1), fixed(x, 2), signed(x, 1),
  x < 0 ? "" : (pm(x) || "").replace(" \u00b1 ", "")].join(" ")).join("\n")`)
	got := strings.Split(text, "\n")
	if len(got) != len(want) {
		t.Fatalf("%d lines, not %d: %.300s", len(got), len(want), text)
	}
	bad := 0
	for i, w := range want {
		if g := strings.ReplaceAll(got[i], ",", ""); g != w { // the page has separators
			if bad++; bad <= 20 {
				t.Errorf("the page has %q, Go %q", g, w)
			}
		}
	}
}

// inThePage is what the body of a function returns that is part of the page's
// own script.
func inThePage(t *testing.T, body string) string {
	t.Helper()
	page := write(t, sample(t, "mine", "Riptide"))
	page = regexp.MustCompile(`<meta http-equiv="Content-Security-Policy"[^>]*>`).ReplaceAllString(page, "")
	end := strings.LastIndex(page, "})();")
	if end < 0 {
		t.Fatal("no end of the page's script")
	}
	page = page[:end] + `
document.querySelector("main").textContent = "LIST\n" + (() => { ` + body + ` })() + "\nEND";
` + page[end:]
	_, text := open(t, os.Getenv("OBPL_CHROME"), page, "")
	text, begun := strings.CutPrefix(strings.TrimSpace(text), "LIST\n")
	text, ended := strings.CutSuffix(text, "\nEND")
	if !begun || !ended {
		t.Fatalf("the page has %.300q", text)
	}
	return text
}

// The page adds hands up as the summary does: the mean, its ± and the net have the
// same digits, also when one lies halfway between two that are shown.
func TestThePagesSums(t *testing.T) {
	testtier.Release(t)
	hands := [][]int64{{0, 5}, {0, -5}, {5, 5}, {25}, {0, 0, 15}, {1, 2}, {50, -100, 0, 0}} // chips
	r := rand.New(rand.NewPCG(7, 8))
	for i := range 3000 {
		nets := make([]int64, 1+r.IntN(2+i%60))
		for j := range nets {
			nets[j] = []int64{r.Int64N(11) * 5, -r.Int64N(5) * 50, r.Int64N(40001) - 20000}[r.IntN(3)]
		}
		hands = append(hands, nets)
	}
	var want []string
	bb := make([][]float64, len(hands))
	for i, nets := range hands {
		var b figures.Bot
		for _, net := range nets {
			b.Endings[0].Hand(net, 0)
			bb[i] = append(bb[i], float64(net)/100)
		}
		s := spots.SumsOf(&b, 100).All
		want = append(want, fmt.Sprintf("%v %v %v", s.Net, s.Mean(), s.SE2()))
	}
	list, err := json.Marshal(bb)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(inThePage(t, `return `+string(list)+`.map(nets => { const s = new Sum(); for (const x of nets) s.count(x); return [s.net, s.mean, s.se2].join(" "); }).join("\n")`), "\n")
	if len(got) != len(want) {
		t.Fatalf("%d sums, not %d", len(got), len(want))
	}
	bad := 0
	for i, w := range want {
		var a, b [3]float64
		if _, err := fmt.Sscan(got[i], &a[0], &a[1], &a[2]); err != nil {
			t.Fatalf("%q: %v", got[i], err)
		}
		fmt.Sscan(w, &b[0], &b[1], &b[2])
		if a != b {
			if bad++; bad <= 20 {
				t.Errorf("%v: the page has %s, Go %s", hands[i], got[i], w)
			}
		}
	}
	if se2 := strings.Fields(want[0])[2]; se2 != "0.05" {
		t.Errorf("0 and 5 chips have ± %s", se2)
	}
}
