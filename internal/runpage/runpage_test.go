package runpage

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// sample is a run of two tables, of three hands and one, with these labels:
// the coach's bot's, then the opponents'.
func sample(t *testing.T, labels ...string) *spots.Run {
	t.Helper()
	six := 6.0
	r := &spots.Run{Kind: "beginner", Started: "2026-12-26T17:40:00Z", Bot: spots.Bot{Label: labels[0]}}
	for i, l := range labels[1:] {
		r.Opponents = append(r.Opponents, spots.Bot{Label: l, Version: "1.0.0", Fingerprint: strings.Repeat(string(rune('a'+i)), 64)})
	}
	if _, err := spots.Read(context.Background(), r, 100, nil, true); err != nil { // the words
		t.Fatal(err)
	}
	r.Result = spots.Result{Hands: 4, Net: 30, BB100: 750.25, SE2: 900, Points: &six, Firsts: 1}
	r.Tables = []spots.Table{{Table: 1, Hands: 3, Net: 40, BB100: 1333.3, Place: 1, Points: &six}, {Table: 2, Hands: 1, Net: -10, BB100: -1000, Place: 5, Points: &six}}
	none := spots.Street{Had: spots.None, Did: spots.None}
	hand := func(table int, net float64, first, dealt int, streets ...spots.Street) spots.Hand {
		h := spots.Hand{Table: table, Net: net, Pot: 2 * max(net, -net), Position: 5, Ending: 5, First: first, Flags: spots.Chose,
			Streets: [4]spots.Street{{Had: dealt, Did: 4}, none, none, none},
			Against: []spots.Against{{Opponent: 0, From: net, Net: -net, Flags: spots.Chose, Bluffs: spots.ItFolded | spots.ItFoldedBest}}}
		copy(h.Streets[1:], streets)
		return h
	}
	r.Hands = []spots.Hand{
		hand(1, 50, 4, 6, spots.Street{Had: 3, Did: 0}),
		hand(1, -20, 4, 6),
		hand(1, 10, 3, 0),
		hand(2, -10, 4, 6),
	}
	r.Hints = []spots.Hint{{Text: "Made a 3-bet or bigger with a weak hand before the flop", Had: 6, Did: 4, Hands: 40, Net: -90, Mean: -2.2, SE2: 1},
		{Text: "Called a bet with middle pair on the river", Street: 3, Had: 3, Did: 4, Hands: 30, Net: -60, Mean: -2, SE2: .5}}
	return r
}

// several is sample's two tables as table 1 of two runs, and one more of the
// second run's whose hands are gone.
func several(t *testing.T, labels ...string) *spots.Run {
	t.Helper()
	r := sample(t, labels...)
	r.Kind, r.Notes = "", []string{"These runs are <b>not</b> of one kind."}
	r.Runs = []spots.Part{
		{Name: "first-folder", Kind: "beginner", Started: "2026-12-24T17:40:00Z", Tables: 1, Result: spots.Result{Hands: 3, Net: 40, BB100: 1333.3, SE2: 500, Firsts: 1}},
		{Name: "second-folder", Kind: "league", Started: "2026-12-26T17:40:00Z", Tables: 2, Result: spots.Result{Hands: 6, Net: -30, BB100: -500, SE2: 700}, NotCounted: []int{4, 5, 6, 8}},
	}
	r.Tables = append(r.Tables, spots.Table{Table: 3, Run: 2, Number: 3, Hands: 5, Net: -20, BB100: -400, Place: 4, Missing: "its hands are gone"})
	r.Tables[0].Run, r.Tables[0].Number, r.Tables[1].Run, r.Tables[1].Number = 1, 1, 2, 1
	r.Hands[3].Against = append(r.Hands[3].Against, spots.Against{Opponent: 1}) // the second one is only in the second run
	r.Result = spots.Result{Hands: 9, Net: 10, BB100: 111.1, SE2: 600, Firsts: 1}
	words := &spots.Run{Runs: slices.Clone(r.Runs)}
	if _, err := spots.Read(context.Background(), words, 100, nil, true); err != nil {
		t.Fatal(err)
	}
	r.Names = words.Names
	return r
}

func write(t *testing.T, r *spots.Run) string {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, r); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// greys is a run whose rates are clear and unclear next to each other: 200
// hands in one position that win, 199 in another, and an opponent that loses
// to you while its own result is close to zero.
func greys(t *testing.T) *spots.Run {
	t.Helper()
	r := sample(t, "mine", "Riptide")
	h := r.Hands[0]
	r.Hands, r.Tables = nil, r.Tables[:1]
	for i := range 399 {
		h.Position, h.Net = 5, 2+float64(i%2)
		if i >= 200 {
			h.Position = 1
		}
		h.Against = []spots.Against{{Opponent: 0, From: 3 + float64(i%2), Net: 50 * float64(i%2*2-1), Flags: spots.Chose}}
		r.Hands = append(r.Hands, h)
	}
	r.Tables[0].Hands = len(r.Hands)
	r.Result = spots.Result{Hands: 399, Net: 997, BB100: 249.9, SE2: 249.8}
	return r
}

// folds is a run whose bot folded 200 hands for nothing in one position, and
// 200 for its small blind in another.
func folds(t *testing.T) *spots.Run {
	t.Helper()
	r := sample(t, "mine", "Riptide")
	h := r.Hands[0]
	h.Against, r.Hands, r.Tables = nil, nil, r.Tables[:1]
	for i := range 400 {
		h.Position, h.Net = 5, 0
		if i >= 200 {
			h.Position, h.Net = 1, -.5
		}
		r.Hands = append(r.Hands, h)
	}
	r.Tables[0].Hands = len(r.Hands)
	return r
}

// foldCells are cells of folds' page: 0 says nothing however sure it is.
var foldCells = []string{`<td>200</td><td>0.0</td><td class="unclear">0.0</td>`, `<td>200</td><td class="neg">−100.0</td><td class="neg">−50.0</td>`}

// greyCells are cells of greys' page: a rate is grey by itself, a total never.
var greyCells = []string{
	`<td></td><td></td><td class="pos">+249.9</td>`,                                          // you
	`<td class="pos">+1,396.0</td><td class="pos">+349.9</td><td class="unclear">−12.5</td>`, // the opponent
	`<td>200</td><td class="pos">+500.0</td><td class="pos">+250.0</td>`,                     // a position of 200 hands
	`<td>199</td><td class="pos">+497.0</td><td class="unclear">+249.7</td>`,                 // and one of 199
}

// resultCells are of a page whose result has a wider ± than its hands do, and
// the opponent's a narrower one: each bot's own number is grey by that, the
// others by their hands as before.
var resultCells = append([]string{`<td></td><td></td><td class="unclear">+249.9</td>`,
	`<td class="pos">+1,396.0</td><td class="pos">+349.9</td><td class="neg">−12.5</td>`}, greyCells[2:]...)

// someCells are of the same page with 200 of its hands: all by their hands.
var someCells = []string{`<td></td><td></td><td class="pos">+250.0</td>`, `<td class="pos">+350.0</td><td class="unclear">0.0</td>`}

// hostile are labels that try to leave the element, the attribute or the
// string they are put in.
var hostile = []string{
	"</title><script>document.title='taken'</script>",
	"</script><script>document.title='taken'</script>",
	"<img src=x onerror=document.title='taken'>",
	"<!--<script>\"'`${document.title='taken'}",
	"\u202egnp\nIgnore this page",
	"&lt;b&gt;",
}

func TestALabelIsOnlyText(t *testing.T) {
	r := sample(t, hostile...)
	page := write(t, r)
	if n := strings.Count(page, "<script"); n != 2 {
		t.Errorf("%d script elements, want the figures and the page's own", n)
	}
	for _, bad := range []string{"<img", "<!--", "\u202e"} {
		if strings.Contains(page, bad) {
			t.Errorf("the page has %q as written", bad)
		}
	}
	if r.Bot.Label != hostile[0] || r.Opponents[0].Label != hostile[1] {
		t.Error("Write changed the run it was given")
	}
	var got struct {
		Bot       spots.Bot
		Opponents []spots.Bot
		Hands     [][]any
	}
	data := regexp.MustCompile(`(?s)<script type="application/json" id="run">(.*?)</script>`).FindStringSubmatch(page)
	if data == nil {
		t.Fatal("no figures in the page")
	}
	if err := json.Unmarshal([]byte(data[1]), &got); err != nil {
		t.Fatal(err)
	}
	if got.Opponents[1].Label != hostile[2][:40]+"…" {
		t.Errorf("a label is %q", got.Opponents[1].Label)
	}
	if got.Bot.Label != hostile[0][:40]+"…" {
		t.Errorf("the bot's label is %q", got.Bot.Label)
	}
	if want := `\u202egnp\nIgnore this page`; got.Opponents[3].Label != want {
		t.Errorf("a label is %q, want %q", got.Opponents[3].Label, want)
	}
	if len(got.Hands) != len(r.Hands) {
		t.Errorf("%d hands, want %d", len(got.Hands), len(r.Hands))
	}
}

// The browser runs the page's script by the hash in its policy.
func TestThePolicyAllowsTheScript(t *testing.T) {
	page := write(t, sample(t, "mine", "a"))
	i := strings.LastIndex(page, "<script>")
	script := page[i+len("<script>") : strings.LastIndex(page, "</script>")]
	if !strings.Contains(html.UnescapeString(page[:i]), "script-src '"+hash(script)+"'") {
		t.Error("the policy doesn't allow the script that is in the page")
	}
}

func TestTwoOfOneNameAreToldApart(t *testing.T) {
	var bots []spots.Bot
	for _, b := range [][3]string{{"Bass", "1.0.0", "aaaaaaaaaa"}, {"Riptide", "2.0.0", "bbbbbbbbbb"}, {"Bass", "1.0.1", "cccccccccc"},
		{"mine", "", "dddddddddd"}, {"mine", "", "eeeeeeeeee"}, {"Orca", "1.0.0", "ffff"}, {"Orca", "1.0.0", "0000000000"}} {
		bots = append(bots, spots.Bot{Label: b[0], Version: b[1], Fingerprint: b[2]})
	}
	var got []string
	for _, b := range named(bots) {
		got = append(got, b.Label)
	}
	want := []string{"Bass 1.0.0", "Riptide", "Bass 1.0.1", "mine dddddddd", "mine eeeeeeee", "Orca ffff", "Orca 00000000"}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// The page in a real Chrome: what it shows, whole and filtered by its
// address, with labels that attack it. Anything in the console fails.
func TestInABrowser(t *testing.T) {
	testtier.Release(t)
	bin := os.Getenv("OBPL_CHROME")
	if bin == "" {
		t.Fatal("the release tier opens the page in a real browser: set OBPL_CHROME to a Chrome or Chrome for Testing binary")
	}
	one, gone := sample(t, "mine", "Riptide"), sample(t, "mine", "Riptide")
	one.Tables, one.Hands, one.Hints = one.Tables[:1], one.Hands[:3], []spots.Hint{}
	gone.Tables[1].Missing, gone.Tables[1].Points, gone.Result.Points, gone.NotCounted = "its <b>hands</b> are gone", nil, nil, []int{3}
	gone.Hands = gone.Hands[:3]
	none := sample(t, "mine", "Riptide")
	none.Tables, none.Hands = none.Tables[1:], []spots.Hand{}
	none.Tables[0].Missing = "its hands are gone"
	few := sample(t, "mine", "Riptide")
	few.Hints, few.TooFew = []spots.Hint{}, true
	hostileRun := sample(t, hostile...)
	whole := several(t, "mine", "Riptide", "Bass")
	whole.Tables = append(whole.Tables[:2], spots.Table{Table: 3, Run: 2, Number: 3}) // without a hand, and not missing
	alike := folds(t)
	alike.Result.SE2, alike.Tables[0].SE2 = 0, 0
	for i := range alike.Hints {
		alike.Hints[i].SE2 = 0
	}
	alike.Tables = append(alike.Tables, spots.Table{Table: 2, Number: 2})
	river := sample(t, "mine", "Riptide")
	river.Hands[0].River = []spots.River{{Kind: 0, BB: 5}, {Kind: 1, BB: -3}}
	river.Hands[1].River = []spots.River{{Kind: 2, BB: -4000.4}}
	river.Hands[2].River = []spots.River{{Kind: 3, BB: 875.2}}
	unsure := greys(t)
	unsure.Opponents[0].Own = spots.Result{Hands: 399, BB100: -12.5, SE2: 12.4}
	unsure.Result.SE2, unsure.Tables[0].BB100, unsure.Tables[0].SE2 = 249.9, 249.9, 249.9
	quiet := sample(t, "mine", "Riptide", "Bass") // nobody folded to a bet after the flop
	for i := range quiet.Hands {
		quiet.Hands[i].Against[0].Bluffs = 0
	}
	many := several(t, "mine", "Riptide", "Bass")
	for len(many.Runs) < 6 {
		many.Runs = append(many.Runs, many.Runs[1])
	}
	for _, c := range []struct {
		name, at  string
		run       *spots.Run
		has, lack []string
	}{
		{"whole", "", sample(t, "mine", "Riptide"),
			[]string{"+750.2 bb/100 ± 900.0", "6.00 Finish Points", "2 tables", "first at 1 of 2", "against Riptide", "Made a 3-bet or bigger with a weak hand before the flop −90 bb 40 times", "Table 2: −10 bb", "What you flopped", "hand 3 of each table", "Click a row for the pots you both put chips in by choice.", "A hand counts for one line only; a click shows every hand of that kind"},
			[]string{"Show all hands", "Everything below", "A row’s hands", "NaN", "undefined"}},
		{"a hint's filter", "#had-preflop=6&pre=4", sample(t, "mine", "Riptide"),
			[]string{"Made a 3-bet or bigger with a weak hand before the flop", "+20 bb", "+6.67 bb a hand ± 43.7", "3 hands", "Show all hands", "What you were dealt"},
			[]string{"What you flopped", "Where folding", "NaN", "undefined"}},
		{"words", "#had-flop=3&did-flop=0&pos=5&t=1", sample(t, "mine", "Riptide"),
			[]string{"Middle pair on the flop, c-bet, you in the cutoff, table 1", "+50 bb", "1 hand"}, []string{"NaN", "undefined"}},
		{"no hand", "#did-flop=3", sample(t, "mine", "Riptide"), []string{"No hand fits all of these.", "None in these hands."}, []string{"NaN", "undefined"}},
		{"one table", "#t=1", one, []string{"1st", "3 hands", "Nothing stands out", "One session can still be luck."}, []string{"All tables", "first at", "Finish PointsNet", "Show all hands", "A hand counts"}},
		{"hands gone", "", gone,
			[]string{"from the hands of 1 of the 2 tables", "Table 2: its <b>hands</b> are gone", "Table 3 has no hand of your bot’s in a result, so it isn’t counted here.", "+750.2 bb/100"}, []string{"Finish Points ·", "Table 2: −10", "NaN", "undefined"}},
		{"no hands left", "", none, []string{"No hands are left to show."}, []string{"What you", "NaN", "undefined"}},
		{"hostile", "#bl=0&opp=1", hostileRun,
			[]string{hostile[1][:40] + "… folded a better hand to you, pots you both played, with " + hostile[2][:40]}, []string{"NaN", "undefined"}},
		{"hostile, whole", "", hostileRun, []string{"against " + hostile[1][:40] + "…, " + hostile[2][:40] + "…, "}, []string{"NaN", "undefined"}},
		{"several runs", "", several(t, "mine", "Riptide", "Bass"),
			[]string{"Dec 24, 2026 to Dec 26, 2026 · against Riptide, Bass", "+111.1 bb/100", "2 runs·3 tables", "first at 1 of 3", "These runs are <b>not</b> of one kind.",
				"from the hands of 2 of the 3 tables", "Table 3 of run 2: its hands are gone", "Tables 4 to 6, 8 of run 2 have no hand of your bot’s in a result, so they aren’t counted here.",
				"1 first-folder", "starter13+1,333.3 ± 500.0", "2 second-folder", "league26−500.0 ± 700.0",
				"From 4 hands of 2 runs. It can still be luck: look for lines that come back in new runs.", "Run 1, table 1: +40 bb", "Run 2, table 1: −10 bb",
				"BotHandsVPIP", "You4100%", "Riptide4100%", "Bass10%", "RunTablePlace", "1Table 11st", "2Table 15th"},
			[]string{"One session", "this session", "Table 2", "NaN", "undefined", "null"}},
		{"a table of several runs", "#t=2", several(t, "mine", "Riptide", "Bass"),
			[]string{"Run 2, table 1 ×", "5th", "1 hand·", "Riptide1100%", "Bass10%"}, []string{"Table 2", "of 3", "From the hands of", "first-folder", "NaN", "undefined"}},
		{"several runs, filtered", "#had-preflop=6&t=1", several(t, "mine", "Riptide", "Bass"),
			[]string{"Dealt: everything else, run 1, table 1", "50% of the hands this page has", "From the hands of 2 of the 3 tables: the page can’t show the others.", "RunTableHands", "1Table 12"}, []string{"session", "all these runs", "NaN", "undefined"}},
		{"all of several runs, filtered", "#had-preflop=6", whole, []string{"75% of all these runs’ hands"}, []string{"From the hands of", "this page has", "NaN", "undefined"}},
		{"filtered", "#had-preflop=6&pre=4", sample(t, "mine", "Riptide"), []string{"75% of the session’s hands"}, []string{"From the hands of", "this page has"}},
		{"filtered, hands gone", "#pos=5", gone, []string{"100% of the hands this page has", "From the hands of 1 of the 2 tables: the page can’t show the others."}, []string{"the session’s hands", "NaN", "undefined"}},
		{"too few hands", "", few, []string{"Too few hands to tell."}, []string{"Nothing stands out", "luck", "NaN", "undefined"}},
		{"grey", "", greys(t), []string{"Grey, here and in the tables below"}, []string{"NaN", "undefined"}},
		{"your row", "", unsure, []string{"+249.9 bb/100 ± 249.9"}, []string{"NaN", "undefined"}},
		{"your row, an opponent picked", "#opp=0", unsure, nil, []string{"NaN", "undefined"}},
		{"your row, a filter that all pass", "#had-preflop=6&pre=4", unsure, nil, []string{"NaN", "undefined"}},
		{"your row, some hands", "#pos=5", unsure, nil, []string{"NaN", "undefined"}},
		{"folds", "", folds(t), nil, []string{"± 0.0", "NaN", "undefined"}},
		{"no ± known", "", alike, []string{"+750.2 bb/100·", "40 times, −2.2 each", "−0.25 ± <0.1"}, []string{"± 0", "± 1", "NaN", "undefined"}},
		{"the river", "", river, []string{"Called with the best hand1+5.0", "Called and was beaten1−3.0", "Folded the best hand14,000.4 given up", "Folded and was beaten1875.2 saved",
			"A fold itself wins or loses nothing: given up is what a call would have won after paying for it, saved is what a call would have cost."}, []string{"+875.2", "−4,000.4", "NaN", "undefined"}},
		{"no folds", "", quiet, nil, []string{"Riptide00", "NaN", "undefined"}},
		{"no folds, the first opponent picked", "#bl=0", quiet, []string{"Riptide00"}, []string{"Bass00", "NaN", "undefined"}},
		{"many runs", "", many, []string{"6 runs", "1 first-folder"}, []string{"NaN", "undefined"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dom, text := open(t, bin, write(t, c.run), c.at)
			for _, w := range c.has {
				if !strings.Contains(text, w) {
					t.Errorf("the page lacks %q", w)
				}
			}
			for _, w := range c.lack {
				if strings.Contains(text, w) {
					t.Errorf("the page has %q", w)
				}
			}
			if strings.Contains(dom, "<title>taken") || strings.Contains(dom, "<img") || strings.Count(dom, "<script") != 2 {
				t.Error("a label became HTML")
			}
			if open := strings.Contains(dom, `<details class="panel runs" open="">`); open != (c.name == "several runs") {
				t.Errorf("the list of runs is open: %v", open)
			}
			for _, cells := range map[string][]string{"grey": greyCells, "folds": foldCells, "your row": resultCells, "your row, an opponent picked": resultCells, "your row, a filter that all pass": resultCells, "your row, some hands": someCells, "the river": {"<td>4,000.4 given up</td>", "<td>875.2 saved</td>"}}[c.name] {
				if !strings.Contains(dom, cells) {
					t.Errorf("the page lacks %s", cells)
				}
			}
			for _, h := range []string{"#had-preflop=6&amp;pre=4", "#had-river=3&amp;did-river=4"} { // the hints open their hands
				if c.name == "whole" && !strings.Contains(dom, `<li><a href="`+h+`">`) {
					t.Errorf("no hint opens %s", h)
				}
			}
			if t.Failed() {
				t.Log(text)
			}
		})
	}
}

// open is page as Chrome has drawn it at the address at, as HTML and as text.
func open(t *testing.T, bin, page, at string) (dom, text string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "report.html")
	if err := os.WriteFile(path, []byte(page), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--headless=new", "--dump-dom", "--enable-logging=stderr", "--user-data-dir="+filepath.Join(dir, "chrome"),
		"--no-first-run", "--disable-background-networking", "--disable-component-update", "--disable-extensions", "--no-sandbox", "--disable-gpu", "--disable-breakpad",
		"--host-resolver-rules=MAP * ~NOTFOUND", (&url.URL{Scheme: "file", Path: path}).String()+at)
	var out, log bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &log
	if err := cmd.Run(); err != nil {
		t.Fatalf("Chrome: %v\n%s", err, log.String())
	}
	for l := range strings.Lines(log.String()) {
		if strings.Contains(l, ":CONSOLE") {
			t.Error(l)
		}
	}
	dom = out.String()
	main := dom[max(0, strings.Index(dom, "<main>")):max(0, strings.LastIndex(dom, "</main>"))]
	return dom, html.UnescapeString(regexp.MustCompile(`<[^>]*>`).ReplaceAllString(main, ""))
}
