package cmd

import (
	"strings"
	"testing"
)

// The baseline every collaboration ticket builds on (pin #55): two clones that
// cannot see each other each create a task, and the merge keeps both files.
func TestTwoClonesCreateAndMerge(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")

	cs.pin("alice", "todo", "Alice writes the parser")
	cs.commitAll("alice", "alice: add task")

	cs.pin("bob", "todo", "Bob fixes the build")
	cs.commitAll("bob", "bob: add task")

	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("merge of two independent creates should be clean: %v\n%s", err, out)
	}
	cs.push("bob")
	if out, err := cs.pullMerge("alice"); err != nil {
		t.Fatalf("alice could not fast-forward to the merge: %v\n%s", err, out)
	}

	for _, name := range []string{"alice", "bob"} {
		files := cs.taskFiles(name)
		if len(files) != 2 {
			t.Fatalf("%s: want both tasks after merge, got %v", name, files)
		}
		joined := strings.Join(files, " ")
		for _, want := range []string{"alice-writes-the-parser", "bob-fixes-the-build"} {
			if !strings.Contains(joined, want) {
				t.Errorf("%s: task %q missing after merge: %v", name, want, files)
			}
		}
	}
	cs.assertNothingEscaped()
}

// The fault the key work exists to remove, pinned so it cannot be forgotten:
// with sequential ids both clones mint #1, and after the merge the number
// names two tasks. This test asserts today's behaviour. It is expected to be
// rewritten when numbers leave the shared files (pin #58).
func TestTwoClonesCollideOnSequentialNumber(t *testing.T) {
	cs := newCloneSet(t, "alice", "bob")

	cs.pin("alice", "todo", "Alice writes the parser")
	cs.commitAll("alice", "alice: add task")
	cs.pin("bob", "todo", "Bob fixes the build")
	cs.commitAll("bob", "bob: add task")

	cs.push("alice")
	if out, err := cs.pullMerge("bob"); err != nil {
		t.Fatalf("merge failed: %v\n%s", err, out)
	}

	files := cs.taskFiles("bob")
	if len(files) != 2 || !strings.HasPrefix(files[0], "001-") || !strings.HasPrefix(files[1], "001-") {
		t.Fatalf("expected both clones to have minted 001, got %v", files)
	}
	if out, ok := cs.pinTry("bob", "show", "1"); ok {
		t.Fatalf("pin show 1 should refuse an ambiguous number, got:\n%s", out)
	}
}
