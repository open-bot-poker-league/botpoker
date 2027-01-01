package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/open-bot-poker-league/botpoker/internal/testtier"
)

// PyTorch and Go agree on Piranha: train/check.py reads this package's
// batch file and weights, and matches its logits and log probabilities
// against selfplay's. It needs a Python with PyTorch, named by
// OBPL_TRAIN_PYTHON; without one the test is skipped.
func TestTorchAgreesWithGo(t *testing.T) {
	t.Parallel()
	testtier.Push(t)
	python := os.Getenv("OBPL_TRAIN_PYTHON")
	if python == "" {
		t.Skip("OBPL_TRAIN_PYTHON names no Python with PyTorch")
	}
	bin := filepath.Join(t.TempDir(), "selfplay")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	args := []string{"check.py", "--selfplay", bin}
	// Piranha's own weights too, when the fish data is here (OBPL_FISH_DATA,
	// as for starterbots/build): random weights can't stand in for every layer.
	if dir := os.Getenv("OBPL_FISH_DATA"); dir != "" {
		if w, err := filepath.Abs(filepath.Join(dir, "piranha", "piranha.bin")); err == nil {
			if _, err := os.Stat(w); err == nil {
				args = append(args, "--weights", w)
			}
		}
	}
	check := exec.Command(python, args...)
	check.Dir = ".."
	check.Env = append(os.Environ(), "TMPDIR="+t.TempDir()) // PyTorch leaves a folder there
	out, err := check.CombinedOutput()
	if err != nil {
		t.Fatalf("check.py: %v\n%s", err, out)
	}
	t.Logf("%s", out)
}
