package cmd

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"punchlist/config"
	"punchlist/internal/projectlock"
)

// The codes a --json failure carries, for a script to branch on. They are
// part of pin's output: add to them, do not rename them.
const (
	codeError     = "error"      // anything without a code of its own
	codeUsage     = "usage"      // the command line itself was refused
	codeNoProject = "no_project" // no punchlist here
	codeNotFound  = "not_found"  // no such task
	codeAmbiguous = "ambiguous"  // the reference names more than one task
	codeConflict  = "conflict"   // a sync conflict copy sits beside the task
	codeBusy      = "busy"       // another pin holds the write lock: retry
)

var errTaskNotFound = errors.New("not found")

// codedError gives an error its code without changing what it says.
type codedError struct {
	code string
	err  error
}

func (e codedError) Error() string { return e.err.Error() }
func (e codedError) Unwrap() error { return e.err }

// errorCode names the kind of failure err is.
func errorCode(err error) string {
	var coded codedError
	switch {
	case errors.As(err, &coded):
		return coded.code
	case errors.Is(err, config.ErrPunchlistNotFound):
		return codeNoProject
	case errors.Is(err, errTaskNotFound):
		return codeNotFound
	case errors.Is(err, errAmbiguousKey):
		return codeAmbiguous
	case errors.Is(err, projectlock.ErrBusy):
		return codeBusy
	}
	return codeError
}

var (
	// what this run failed with, kept for the envelope
	failureCode     string
	failureMessages []string
	// a command that already printed its JSON answer gets no second document
	jsonWritten bool
)

// recordFailure remembers one reported error; the first specific code wins.
func recordFailure(code, message string) {
	if failureCode == "" || failureCode == codeError {
		failureCode = code
	}
	message = strings.TrimPrefix(strings.TrimSpace(message), "Error: ")
	if message != "" {
		failureMessages = append(failureMessages, message)
	}
}

// jsonRequested reports whether the command line asked for --json. Words after
// "--" are arguments, not flags.
func jsonRequested(args []string) bool {
	asked := false
	for _, a := range args {
		switch a {
		case "--":
			return asked
		case "--json", "--json=true":
			asked = true
		case "--json=false":
			asked = false
		}
	}
	return asked
}

// writeErrorEnvelope prints {"error":{"code","message"}} for a failed run that
// asked for JSON. The prose on stderr and the exit status stay as they were.
func writeErrorEnvelope(w io.Writer, args []string) {
	if !jsonRequested(args) || jsonWritten || failureCode == "" {
		return
	}
	var envelope struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	envelope.Error.Code = failureCode
	envelope.Error.Message = strings.Join(failureMessages, "\n")
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.Encode(envelope)
}

// die ends a run that failed before or outside a command: the prose goes to
// stderr, the envelope to stdout when JSON was asked for.
func die(code, message string) {
	message = redactSecrets(message)
	os.Stderr.WriteString(message)
	recordFailure(code, message)
	writeErrorEnvelope(os.Stdout, os.Args[1:])
	os.Exit(1)
}
