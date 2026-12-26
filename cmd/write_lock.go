package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"punchlist/config"
	"punchlist/internal/projectlock"

	"github.com/spf13/cobra"
)

var commandWriteLock *projectlock.Lock

// commandStarted says cobra accepted the command line and reached the pre-run
var commandStarted bool

func acquireCommandWriteLock(cmd *cobra.Command, args []string) error {
	commandStarted = true
	if !mutatesPunchlist(cmd) || commandWriteLock != nil {
		return nil
	}
	// help mutates nothing; taking the lock for it lets a reader that closes
	// the pipe early (pin todo --help | head) kill pin while it holds the lock
	if wantsHelp(args) {
		return nil
	}
	// read --body-file / --file sources BEFORE the lock: a stdin body that is
	// slow to arrive (or typed at a terminal) must not hold the scope (pin #21)
	if err := preloadTextSources(cmd, args); err != nil {
		return err
	}
	// Cross-scope task creation resolves and locks its destination itself.
	for _, arg := range args {
		if isPathToken(arg) {
			return nil
		}
	}
	root, err := config.FindPunchlistRoot()
	if err != nil {
		return err
	}
	if err := checkMinPin(root); err != nil {
		return err
	}
	commandWriteLock, err = projectlock.Acquire(root, 3*time.Second)
	return err
}

func releaseCommandWriteLock(_ *cobra.Command, _ []string) {
	if commandWriteLock == nil {
		return
	}
	if err := commandWriteLock.Release(); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: could not release punchlist write lock: %v\n", err)
	}
	commandWriteLock = nil
}

func mutatesPunchlist(cmd *cobra.Command) bool {
	switch cmd.CommandPath() {
	case "pin todo", "pin start", "pin done", "pin notdo", "pin block", "pin confirm", "pin propose",
		"pin due", "pin note", "pin note rm", "pin pri",
		"pin tag", "pin tag set", "pin tag rm", "pin meta", "pin check",
		"pin acceptance add", "pin acceptance rm", "pin acceptance set",
		"pin section set", "pin section add", "pin problem", "pin approach",
		"pin del", "pin compact", "pin renumber", "pin keys on", "pin keys off", "pin keys local",
		"pin share", "pin private", "pin assign", "pin set", "pin retitle",
		"pin dupe", "pin milestone", "pin component", "pin fixed", "pin verified", "pin reopen":
		return true
	default:
		return false
	}
}

func withProjectWriteLock(root string, fn func() error) error {
	// every locked write passes here or through acquireCommandWriteLock, so
	// this is where a scope's min_pin is enforced for the paths cobra's
	// pre-run hook does not cover (implicit state changes, browse, doctor
	// --fix, renumber)
	if err := checkMinPin(root); err != nil {
		return err
	}
	// Re-entrant per scope: code running under a scope's lock may need it
	// again (numbering tasks that arrived by a pull happens inside whatever
	// command first loads them). Without this a create waited three seconds
	// on its own lock and then numbered provisionally.
	held := filepath.Clean(root)
	if commandWriteLock != nil || heldRoots[held] > 0 {
		return fn()
	}
	l, err := projectlock.Acquire(root, 3*time.Second)
	if err != nil {
		return err
	}
	heldRoots[held]++
	defer func() {
		heldRoots[held]--
		l.Release()
	}()
	return fn()
}

// heldRoots counts the scopes whose write lock this process holds through
// withProjectWriteLock.
var heldRoots = map[string]int{}
