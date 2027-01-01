// Package runpage writes the page of a run, or of several, report.html: one
// file that opens from the disk, with everything it needs in it.
package runpage

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"strings"

	"github.com/open-bot-poker-league/botpoker/internal/botlabel"
	"github.com/open-bot-poker-league/botpoker/internal/scores/spots"
)

var (
	//go:embed page.html
	pageHTML string
	//go:embed page.css
	pageCSS string
	//go:embed page.js
	pageJS string

	page = template.Must(template.New("page").Parse(pageHTML))

	// policy lets the page run its own script and nothing else, make no
	// request, and turn no text into HTML: names in it are other coaches'.
	policy = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; script-src '" + hash(pageJS) +
		"'; base-uri 'none'; form-action 'none'; require-trusted-types-for 'script'; trusted-types 'none'"
)

func hash(script string) string {
	h := sha256.Sum256([]byte(script))
	return "sha256-" + base64.StdEncoding.EncodeToString(h[:])
}

// Write writes the page of r to w.
func Write(w io.Writer, r *spots.Run) error {
	shown := *r
	shown.Bot.Label = botlabel.Show(r.Bot.Label)
	shown.Opponents = named(r.Opponents)
	// Marshal writes <, > and & as escapes, so no text in it ends the
	// element it is in.
	data, err := json.Marshal(&shown)
	if err != nil {
		return fmt.Errorf("the run's figures: %w", err)
	}
	return page.Execute(w, map[string]any{
		"Policy": policy,
		"Name":   shown.Bot.Label,
		"CSS":    template.CSS(pageCSS),
		"JS":     template.JS(pageJS),
		"Run":    template.JS(data),
	})
}

// named is bots with labels to show, no two alike: two of one name have
// their versions too, and two of one name and version their fingerprints.
func named(bots []spots.Bot) []spots.Bot {
	ways := []func(spots.Bot) string{
		func(b spots.Bot) string { return botlabel.Show(b.Label) },
		func(b spots.Bot) string {
			return strings.TrimSpace(botlabel.Show(b.Label) + " " + botlabel.Show(b.Version))
		},
		func(b spots.Bot) string {
			return botlabel.Show(b.Label) + " " + b.Fingerprint[:min(8, len(b.Fingerprint))]
		},
	}
	out := append([]spots.Bot{}, bots...)
	alike := make([]bool, len(out))
	for i := range alike {
		alike[i] = true
	}
	for _, way := range ways {
		n := map[string]int{}
		for i := range out {
			if alike[i] {
				out[i].Label = way(bots[i])
			}
			n[out[i].Label]++
		}
		for i := range out {
			alike[i] = n[out[i].Label] > 1
		}
	}
	return out
}
