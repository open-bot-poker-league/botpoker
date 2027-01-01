package nn

import (
	"math/rand/v2"

	"github.com/open-bot-poker-league/botpoker/sdk"
)

// Bot plays the net: it samples each move from the net's distribution
// over the legal menu entries, with the seat's random source.
type Bot struct {
	net  *Net
	step Step
}

// New is the bot that plays net.
func New(net *Net) *Bot { return &Bot{net: net} }

// Act is the sdk.Bot move.
func (b *Bot) Act(s sdk.State) sdk.Action { return b.Decide(s, s.Rand) }

// Decide is the move for s, its one draw from rng.
func (b *Bot) Decide(s sdk.State, rng *rand.Rand) sdk.Action {
	b.net.Step(s, rng.Float64(), &b.step)
	return b.step.Action
}

// Step is one move of the net and what went into it: what training
// records of a decision.
type Step struct {
	Obs    Obs
	Mask   Mask              // the menu's legal entries
	Logits [NActions]float32 // the net's output, before the mask
	Entry  int               // the menu entry drawn
	LogP   float64           // its log probability under the masked softmax
	Action sdk.Action        // the entry as a move
}

// Step plays s: it encodes s, runs the net and draws an entry with u, a
// uniform number in [0, 1), filling st.
func (n *Net) Step(s sdk.State, u float64, st *Step) {
	mustFit(s)
	t := read(s)
	t.capStacks()
	st.Mask = t.encode(&st.Obs)
	n.Logits(&st.Obs, &st.Logits)
	st.Entry = pick(&st.Logits, st.Mask, u)
	st.LogP = LogProb(&st.Logits, st.Mask, st.Entry)
	st.Action = t.action(st.Entry)
}
