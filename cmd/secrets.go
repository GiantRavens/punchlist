package cmd

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// The credential scan (pin #66). `pin share` moves a whole ticket into the
// tracked folder, earlier notes and log included, and a push cannot be
// recalled. This is the check on what the ticket holds, where the commit
// guard of pin #57 checks only where it lies.
//
// It is deliberately small: a fixed set of patterns that are almost never
// anything but a credential. pin is not a general secret scanner; chain
// gitleaks or the like through pre-commit.local for wider coverage. The
// doctrine is that a credential does not belong in a ticket, private or
// shared: name where it lives.
//
// Nothing here ever prints the matched text. A refusal names the line and the
// kind, so the terminal, the log and an agent's transcript stay clean.

// secretRule is one pattern. Group 1 of the expression is the secret itself
// (what gets masked and fingerprinted). check, when set, must also accept the
// secret and the whole match: it is how a loose pattern is kept from matching
// ordinary prose.
type secretRule struct {
	name  string
	label string
	re    *regexp.Regexp
	check func(secret, match string) bool
}

// lead stands where \b would: \b does not hold after an underscore, and a
// token in markdown italics (_ghp_..._) starts right after one.
const lead = `(?:^|[^A-Za-z0-9])`

var secretRules = []secretRule{
	{name: "aws-access-key-id", label: "AWS access key id",
		re: regexp.MustCompile(lead + `((?:AKIA|ASIA)[0-9A-Z]{16})(?:[^A-Za-z0-9]|$)`)},
	{name: "github-token", label: "GitHub token",
		re: regexp.MustCompile(lead + `(gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})`)},
	{name: "gitlab-token", label: "GitLab token",
		re: regexp.MustCompile(lead + `(glpat-[A-Za-z0-9_-]{20,})`)},
	{name: "slack-token", label: "Slack token",
		re: regexp.MustCompile(lead + `(xox[abeposr]-[A-Za-z0-9-]{10,})`), check: secretHasDigit},
	// app-level tokens have a fixed shape; xapp-status-icon is a package
	{name: "slack-token", label: "Slack token",
		re: regexp.MustCompile(lead + `(xapp-[0-9]-[A-Z0-9]{8,}-[0-9]+-[A-Za-z0-9]+)`)},
	{name: "slack-webhook", label: "Slack webhook URL",
		re: regexp.MustCompile(`hooks\.slack\.com/services/(T[A-Za-z0-9]+/B[A-Za-z0-9]+/[A-Za-z0-9]{20,})`)},
	{name: "sk-api-key", label: "API key (sk- prefix)",
		re: regexp.MustCompile(lead + `(sk-(?:ant|proj|svcacct|admin)-[A-Za-z0-9_-]{20,})`), check: secretHasDigit},
	// without a vendor prefix the body must be one unbroken run: a hyphenated
	// slug (sk-hynix-2026-...) is a file name, not a key
	{name: "sk-api-key", label: "API key (sk- prefix)",
		re: regexp.MustCompile(lead + `(sk-[A-Za-z0-9]{32,})(?:[^A-Za-z0-9_-]|$)`), check: secretIsMixed},
	{name: "stripe-live-key", label: "Stripe live key",
		re: regexp.MustCompile(lead + `([sr]k_live_[A-Za-z0-9]{16,})`)},
	{name: "google-api-key", label: "Google API key",
		re: regexp.MustCompile(lead + `(AIza[0-9A-Za-z_-]{35})`)},
	{name: "npm-token", label: "npm token",
		re: regexp.MustCompile(lead + `(npm_[A-Za-z0-9]{36})`)},
	{name: "huggingface-token", label: "Hugging Face token",
		re: regexp.MustCompile(lead + `(hf_[A-Za-z0-9]{30,})`), check: secretLooksRandom},
	{name: "telegram-bot-token", label: "Telegram bot token",
		re: regexp.MustCompile(lead + `([0-9]{8,10}:AA[A-Za-z0-9_-]{33})`)},
	{name: "jwt", label: "JSON web token",
		re: regexp.MustCompile(lead + `(eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,})`)},
	{name: "bearer-token", label: "bearer token",
		re: regexp.MustCompile(lead + `(?i:bearer)\s+([A-Za-z0-9._~+/-]{20,}=*)`), check: secretIsTokenish},
	// the password runs to the last @ of the authority, so one that holds an
	// @ is taken whole; the user name may be empty (redis://:pw@host)
	{name: "url-password", label: "password in a URL",
		re: regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/:@]*:([^\s/]+)@[^\s/@]+`), check: urlPasswordIsReal},
	// the value stops before closing punctuation, so the same secret has the
	// same fingerprint at the end of a sentence
	{name: "url-query-secret", label: "secret in a URL query",
		re: regexp.MustCompile("[?&](?i:password|passwd|pwd|secret|client_secret|token|access_token|api_?key)=([^&\\s#\"'`<>]{7,}[^&\\s#\"'`<>).,;])"), check: querySecretIsReal},
}

// pemHeader opens a private key block. It is handled apart from the rules
// because the secret is the block, not the line: the header is the same text
// for every key of its type.
var (
	pemHeader   = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	pemEnd      = regexp.MustCompile(`-----END (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`)
	pemRun      = regexp.MustCompile(`[A-Za-z0-9+/=]{16,}`)
	lowerHex    = regexp.MustCompile(`^[0-9a-f]+$`)
	pemArmor    = regexp.MustCompile(`^(?:Proc-Type|DEK-Info|Version|Comment|Hash|Charset): `)
	pemMaxLines = 5000
)

const (
	pemRule  = "private-key"
	pemLabel = "private key"
)

func hasDigit(s string) bool {
	return strings.ContainsAny(s, "0123456789")
}

func hasLower(s string) bool {
	return strings.ContainsAny(s, "abcdefghijklmnopqrstuvwxyz")
}

func hasUpper(s string) bool {
	return strings.ContainsAny(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
}

func secretHasDigit(secret, _ string) bool { return hasDigit(secret) }

// secretLooksRandom separates a generated key from a phrase that starts the
// same way: a key mixes digits with letters.
func secretLooksRandom(secret, _ string) bool {
	return hasDigit(secret) && (hasLower(secret) || hasUpper(secret))
}

// secretIsMixed asks for digits and both cases, which prose and paths lack.
func secretIsMixed(secret, _ string) bool {
	return hasDigit(secret) && hasLower(secret) && hasUpper(secret)
}

var longHex = regexp.MustCompile(`^[0-9a-fA-F]{32,}$`)

// secretIsTokenish is the bar for what follows the word "bearer": mixed case
// with digits, or a long hex string. "Bearer authentication-per-rfc6750" and
// a source path are neither.
func secretIsTokenish(secret, match string) bool {
	return secretIsMixed(secret, match) || longHex.MatchString(secret)
}

var (
	placeholderWord = regexp.MustCompile(`(?i)^(?:\*+|x+|\.+|pass(?:word|wd)?|pwd|secret|redacted|changeme|token|key|<[^>]*>|\{\{?[^}]*\}\}?|\[[^\]]*\]|%[sv])$`)
	// a shell or CI variable is upper case by convention; $uperS3cret is a
	// password that happens to start with a dollar sign
	placeholderVar = regexp.MustCompile(`^(?:\$\{?[A-Z_][A-Z0-9_]*\}?|\$\(.*\)|%[A-Z_]+%)$`)
	digestTail     = regexp.MustCompile(`@sha(?:256|512):`)
)

// notPlaceholder lets documentation through: user:password@host, a shell
// variable, an angle-bracket slot, a row of stars.
func notPlaceholder(s string) bool {
	return !placeholderWord.MatchString(s) && !placeholderVar.MatchString(s)
}

// urlPasswordIsReal also lets an image reference through:
// docker://alpine:3.19@sha256:... has a tag and a digest, not a password.
func urlPasswordIsReal(secret, match string) bool {
	// host:8443,ops@example.com is a port and then an address
	return notPlaceholder(secret) && !digestTail.MatchString(match) && !portLike.MatchString(secret)
}

// querySecretIsReal asks more than "has a digit": auth=oauth2-flow names a
// method. A generated value is mixed case with digits, a long hex string, or
// long and unbroken.
func querySecretIsReal(secret, match string) bool {
	if !notPlaceholder(secret) {
		return false
	}
	return secretIsMixed(secret, match) || shortHex.MatchString(secret) ||
		(len(secret) >= 16 && unbroken.MatchString(secret) && secretLooksRandom(secret, match))
}

var (
	shortHex = regexp.MustCompile(`^[0-9a-fA-F]{16,}$`)
	unbroken = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	portLike = regexp.MustCompile(`^[0-9]{1,5}[,;]`)
)

// secretHit is one match on one line. Start and End bound the secret inside
// the line, in bytes. Fingerprint identifies this exact text under this rule,
// so an override covers what was looked at and nothing added later. Every
// line of a private key block is a hit, and all of them share the block's
// fingerprint.
type secretHit struct {
	Line        int
	Rule        string
	Label       string
	Start, End  int
	Fingerprint string
}

func secretFingerprint(rule, secret string) string {
	sum := sha256.Sum256([]byte(rule + "\x00" + secret))
	return rule + ":" + hex.EncodeToString(sum[:6])
}

// keyMaterial strips what markdown puts in front of a pasted line.
func keyMaterial(line string) string {
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), ">"))
}

// scanPEM handles a private key that opens on lines[i] at byte start. The
// rest of that line and every line of the block are hits, masked whole, and
// the fingerprint is of the whole block: allowing a bare header quoted in
// prose does not allow a key that is later pasted under the same header. It
// returns the index of the last line the block took.
//
// Where the block ends is decided by its END line when there is one, and
// everything between is taken whatever it looks like: a key pasted as a code
// literal, a list item or a table cell is still the key. With no END line the
// block is the run of following lines that hold key material.
func scanPEM(lines []string, i, start int) ([]secretHit, int) {
	first := strings.TrimRight(lines[i], "\r")
	last := i
	if !pemEnd.MatchString(first[start:]) {
		end := -1
		for j := i + 1; j < len(lines) && j-i <= pemMaxLines; j++ {
			if pemEnd.MatchString(lines[j]) {
				end = j
				break
			}
		}
		if end >= 0 && mostlyKeyMaterial(lines[i+1:end]) {
			last = end
		} else {
			sawBody := false
			for j := i + 1; j < len(lines) && j-i <= pemMaxLines; j++ {
				text := keyMaterial(lines[j])
				switch {
				case soleKeyMaterial(text):
					sawBody = true
					last = j
					continue
				case !sawBody && (text == "" || pemArmor.MatchString(text)):
					continue // armor headers and the blank line after them
				case sawBody && text == "" && j+1 < len(lines) && soleKeyMaterial(keyMaterial(lines[j+1])):
					continue // a key pasted double-spaced
				}
				break
			}
		}
	}
	block := []string{strings.TrimSpace(first[start:])}
	hits := []secretHit{{Line: i + 1, Rule: pemRule, Label: pemLabel, Start: start, End: len(first)}}
	for j := i + 1; j <= last; j++ {
		raw := strings.TrimRight(lines[j], "\r")
		if strings.TrimSpace(raw) == "" {
			continue
		}
		block = append(block, strings.TrimSpace(raw))
		hits = append(hits, secretHit{Line: j + 1, Rule: pemRule, Label: pemLabel, Start: 0, End: len(raw)})
	}
	fp := secretFingerprint(pemRule, strings.Join(block, "\n"))
	for k := range hits {
		hits[k].Fingerprint = fp
	}
	return hits, last
}

// mostlyKeyMaterial is what makes the lines between a header and an END line
// a key and not a ticket: at least half of them carry key material. Two
// mentions of the format in prose, one in the title and one in a note, have
// the ticket's own frontmatter and log between them; taking that as a block
// would withhold the whole ticket from the dry run and tie the override's
// fingerprint to text that pin itself rewrites.
func mostlyKeyMaterial(between []string) bool {
	total, material := 0, 0
	for _, l := range between {
		text := keyMaterial(l)
		if text == "" || pemArmor.MatchString(text) {
			continue
		}
		total++
		if holdsKeyMaterial(text) {
			material++
		}
	}
	return total == 0 || material*2 >= total
}

// holdsKeyMaterial reports a line that carries a run of base64, however it
// is dressed (quotes, a list marker, a table cell). A run of lower-case hex
// alone is a commit hash or a digest, which prose after a quoted header may
// well hold.
func holdsKeyMaterial(text string) bool {
	for _, run := range pemRun.FindAllString(text, -1) {
		if !lowerHex.MatchString(run) {
			return true
		}
	}
	return false
}

// soleKeyMaterial is a line that is key material and nothing else, whatever
// dresses it: a list marker, quotes, a string concatenation. It is the test
// for a block with no END line, where the only evidence is the lines
// themselves. A sentence that happens to hold a long path ("see
// code/punchlist/cmd/secrets.go") is prose: without this, a header quoted in
// one note took the next note into its block, and the block's fingerprint
// changed with every note written after it (pin #68 review).
func soleKeyMaterial(text string) bool {
	core := strings.Trim(text, " \t-*>|\"'`+,;()[]")
	if core == "" || strings.ContainsAny(core, " \t") {
		return false
	}
	return holdsKeyMaterial(core)
}

// scanLine runs the token rules over one line.
func scanLine(line string, lineNo int) []secretHit {
	var hits []secretHit
	for _, rule := range secretRules {
		// step by hand, resuming at the end of the secret and not of the
		// match: the delimiter that closes one token may open the next
		for offset := 0; offset < len(line); {
			loc := rule.re.FindStringSubmatchIndex(line[offset:])
			if loc == nil {
				break
			}
			start, end := offset+loc[2], offset+loc[3]
			secret, match := line[start:end], line[offset+loc[0]:offset+loc[1]]
			if rule.check == nil || rule.check(secret, match) {
				hits = append(hits, secretHit{
					Line: lineNo, Rule: rule.name, Label: rule.label,
					Start: start, End: end,
					Fingerprint: secretFingerprint(rule.name, secret),
				})
			}
			if end <= offset {
				end = offset + 1
			}
			offset = end
		}
	}
	return hits
}

// scanSecrets finds every hit in a ticket's full text, frontmatter included
// (a title is frontmatter). Hits come back in line order.
func scanSecrets(text string) []secretHit {
	var hits []secretHit
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], "\r")
		hits = append(hits, scanLine(line, i+1)...)
		if loc := pemHeader.FindStringIndex(line); loc != nil {
			pemHits, last := scanPEM(lines, i, loc[0])
			hits = append(hits, pemHits...)
			i = last // the body is key material, not text to match tokens in
		}
	}
	sort.SliceStable(hits, func(a, b int) bool {
		if hits[a].Line != hits[b].Line {
			return hits[a].Line < hits[b].Line
		}
		return hits[a].Start < hits[b].Start
	})
	return hits
}

// unallowedHits drops the hits a ticket's scan_allow list already covers.
func unallowedHits(hits []secretHit, allowed []string) []secretHit {
	if len(hits) == 0 || len(allowed) == 0 {
		return hits
	}
	ok := map[string]bool{}
	for _, a := range allowed {
		ok[a] = true
	}
	var rest []secretHit
	for _, h := range hits {
		if !ok[h.Fingerprint] {
			rest = append(rest, h)
		}
	}
	return rest
}

// blobIdentity is what the scan needs from a ticket it has only as bytes (a
// staged blob has no path to hand to task.Parse).
type blobIdentity struct {
	ID        int      `yaml:"id"`
	Key       string   `yaml:"key"`
	ScanAllow []string `yaml:"scan_allow"`
}

// readBlobIdentity reads the frontmatter of raw ticket text. A ticket whose
// frontmatter cannot be read has no allowances, which is the strict answer.
func readBlobIdentity(text string) blobIdentity {
	var ident blobIdentity
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return ident
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return ident
	}
	_ = yaml.Unmarshal([]byte(text[4:4+end]), &ident)
	return ident
}

// hitGroup is a run of hits reported as one thing: a token, or the lines of
// one private key block.
type hitGroup struct {
	Line, EndLine int
	Label         string
}

func groupHits(hits []secretHit) []hitGroup {
	var groups []hitGroup
	lastFP := ""
	for _, h := range hits {
		if n := len(groups); n > 0 && h.Rule == pemRule && h.Fingerprint == lastFP && h.Line <= groups[n-1].EndLine+2 {
			if h.Line > groups[n-1].EndLine {
				groups[n-1].EndLine = h.Line
			}
			continue
		}
		groups = append(groups, hitGroup{Line: h.Line, EndLine: h.Line, Label: h.Label})
		lastFP = h.Fingerprint
	}
	return groups
}

func (g hitGroup) where() string {
	if g.EndLine > g.Line {
		return fmt.Sprintf("lines %d-%d", g.Line, g.EndLine)
	}
	return fmt.Sprintf("line %d", g.Line)
}

// describeHits renders hits for a refusal: line and kind, never the text.
func describeHits(hits []secretHit) string {
	var parts []string
	for _, g := range groupHits(hits) {
		verb := "looks"
		if g.EndLine > g.Line {
			verb = "look"
		}
		parts = append(parts, fmt.Sprintf("%s %s like %s", g.where(), verb, withArticle(g.Label)))
	}
	return strings.Join(parts, "; ")
}

// withArticle puts "a" or "an" before a label, by its first letter.
func withArticle(label string) string {
	if label != "" && strings.ContainsRune("AEIOUaeiou", rune(label[0])) {
		return "an " + label
	}
	return "a " + label
}

// titleHit reports whether a hit sits on the ticket's title. The file name is
// made from the title, so then the path holds the text too.
func titleHit(text string, hits []secretHit) bool {
	lines := strings.Split(text, "\n")
	for _, h := range hits {
		if h.Line < 1 || h.Line > len(lines) {
			continue
		}
		if l := lines[h.Line-1]; strings.HasPrefix(l, "title:") || strings.HasPrefix(l, "# ") {
			return true
		}
	}
	return false
}

// withheldPath is a ticket path with the slug left out: the directory and the
// leading number or key, which is enough to find the file.
func withheldPath(path string) string {
	dir, base := filepath.Split(path)
	head, _, found := strings.Cut(base, "-")
	if !found {
		return dir + "[name withheld]"
	}
	return dir + head + "-[title withheld].md"
}

// maskLine replaces every secret on a line with a marker. Spans that overlap
// or sit inside one another are masked as their union: clipping one to the
// other would print the tail of the wider secret.
func maskLine(line string, hits []secretHit) string {
	if len(hits) == 0 {
		return line
	}
	type span struct {
		start, end int
		labels     []string
	}
	sorted := append([]secretHit(nil), hits...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a].Start < sorted[b].Start })
	var spans []span
	for _, h := range sorted {
		start, end := h.Start, h.End
		if start < 0 {
			start = 0
		}
		if end > len(line) {
			end = len(line)
		}
		if start >= end {
			continue
		}
		if n := len(spans); n > 0 && start <= spans[n-1].end {
			if end > spans[n-1].end {
				spans[n-1].end = end
			}
			known := false
			for _, l := range spans[n-1].labels {
				known = known || l == h.Label
			}
			if !known {
				spans[n-1].labels = append(spans[n-1].labels, h.Label)
			}
			continue
		}
		spans = append(spans, span{start, end, []string{h.Label}})
	}
	for i := len(spans) - 1; i >= 0; i-- {
		sp := spans[i]
		line = line[:sp.start] + "[" + strings.Join(sp.labels, " / ") + " withheld]" + line[sp.end:]
	}
	return line
}

// redactSecrets masks whatever the scan finds in a piece of text that is
// about to be printed for another reason (a doctor finding that quotes a
// line, say).
func redactSecrets(text string) string {
	hits := scanSecrets(text)
	if len(hits) == 0 {
		return text
	}
	byLine := map[int][]secretHit{}
	for _, h := range hits {
		byLine[h.Line] = append(byLine[h.Line], h)
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = maskLine(lines[i], byLine[i+1])
	}
	return strings.Join(lines, "\n")
}

// maskedText is a ticket's text with line numbers, each secret replaced by a
// marker and each line that held one flagged in the margin. It is what
// `pin share --dry-run` prints: everything that would leave, minus the one
// thing that must not be repeated on a screen.
func maskedText(text string, hits []secretHit) string {
	byLine := map[int][]secretHit{}
	for _, h := range hits {
		byLine[h.Line] = append(byLine[h.Line], h)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	width := len(strconv.Itoa(len(lines)))
	var b strings.Builder
	for i, line := range lines {
		line = strings.TrimRight(line, "\r")
		mark := "  "
		if lineHits := byLine[i+1]; len(lineHits) > 0 {
			mark = ">>"
			line = maskLine(line, lineHits)
		}
		fmt.Fprintf(&b, "%s %*d | %s\n", mark, width, i+1, line)
	}
	return b.String()
}

// stagedChangedPaths lists what the next commit would add or change. With
// nothing pending it is empty.
func stagedChangedPaths(top string) ([]string, error) {
	out, err := git(top, "diff", "--cached", "--name-only", "-z", "--diff-filter=ACMR")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, p := range strings.Split(out, "\x00") {
		if p != "" {
			paths = append(paths, p)
		}
	}
	return paths, nil
}

// stagedBlobs reads the index content of each path through one
// `git cat-file --batch`, so a commit touching many tickets costs one process.
// A path with no stage-0 entry (mid-merge, or gone) is left out.
func stagedBlobs(top string, paths []string) (map[string]string, error) {
	return gitBlobs(top, ":0:", paths)
}

// gitBlobs reads each path's content at one place git can name with a
// prefix: ":0:" is the index, "<commit>:" a commit's tree. A path that is not
// there is left out.
func gitBlobs(top, prefix string, paths []string) (map[string]string, error) {
	blobs := map[string]string{}
	var ask []string
	for _, p := range paths {
		// the batch protocol is one name per line; a name with a line break
		// cannot be asked for, and passing it unscanned would be silent
		if strings.ContainsAny(p, "\n\r") {
			return nil, fmt.Errorf("cannot scan a ticket whose path holds a line break: %q", p)
		}
		ask = append(ask, p)
	}
	if len(ask) == 0 {
		return blobs, nil
	}
	var stdin bytes.Buffer
	for _, p := range ask {
		stdin.WriteString(prefix + p + "\n")
	}
	c := exec.Command("git", "cat-file", "--batch")
	c.Dir = top
	c.Stdin = &stdin
	var stderr bytes.Buffer
	c.Stderr = &stderr
	stdout, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	r := bufio.NewReader(stdout)
	var readErr error
	for _, p := range ask {
		header, err := r.ReadString('\n')
		if err != nil {
			readErr = fmt.Errorf("git cat-file: short reply at %s: %v", p, err)
			break
		}
		// "<name> missing": no stage-0 entry (an unmerged path). Tested by
		// suffix, because the name may itself hold spaces.
		if strings.HasSuffix(strings.TrimSpace(header), " missing") {
			continue
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			continue
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			readErr = fmt.Errorf("git cat-file: bad header %q", strings.TrimSpace(header))
			break
		}
		buf := make([]byte, size+1) // content, then one newline
		if _, err := io.ReadFull(r, buf); err != nil {
			readErr = fmt.Errorf("git cat-file: short blob at %s: %v", p, err)
			break
		}
		if fields[1] == "blob" {
			blobs[p] = string(buf[:size])
		}
	}
	_, _ = io.Copy(io.Discard, r)
	if err := c.Wait(); err != nil && readErr == nil {
		readErr = fmt.Errorf("git cat-file: %s", strings.TrimSpace(stderr.String()))
	}
	return blobs, readErr
}

// stagedSecret is a credential found in a ticket the index holds.
type stagedSecret struct {
	Path string
	Ref  string // the ticket's key, or its shared number
	Hits []secretHit
	// InTitle: a hit is on the title, so the file name holds the text too
	InTitle bool
}

// isScopeTicketPath reports whether an index path is a ticket under a pin
// scope's tasks/ folder. Private and trash paths are the path guard's
// business and are refused whatever they hold.
func isScopeTicketPath(top, path string) bool {
	if !strings.HasSuffix(strings.ToLower(path), ".md") {
		return false
	}
	for _, g := range guardedSegments {
		if _, guarded := scopePrefix(path, g.segment); guarded {
			return false
		}
	}
	_, ok := ticketScope(top, path)
	return ok
}

// stagedSecrets scans the ticket content the next commit would carry. It
// reads the index, never the working tree. When nothing is pending (CI, or a
// run by hand on a clean tree) it audits every tracked ticket instead, so the
// same command is the pull-request check.
func stagedSecrets(top string) (found []stagedSecret, audited bool, err error) {
	paths, err := stagedChangedPaths(top)
	if err != nil {
		return nil, false, err
	}
	if len(paths) == 0 {
		// as a hook there is nothing to judge: an empty commit must not be
		// refused for what an earlier commit already carried
		if os.Getenv("PIN_HOOK") != "" {
			return nil, false, nil
		}
		audited = true
		out, lsErr := git(top, "ls-files", "--cached", "-z")
		if lsErr != nil {
			return nil, true, lsErr
		}
		for _, p := range strings.Split(out, "\x00") {
			if p != "" {
				paths = append(paths, p)
			}
		}
	}
	var tickets []string
	for _, p := range paths {
		if isScopeTicketPath(top, p) {
			tickets = append(tickets, p)
		}
	}
	blobs, err := stagedBlobs(top, tickets)
	if err != nil {
		return nil, audited, err
	}
	for _, p := range tickets {
		text, ok := blobs[p]
		if !ok {
			continue
		}
		ident := readBlobIdentity(text)
		hits := unallowedHits(scanSecrets(text), ident.ScanAllow)
		if len(hits) == 0 {
			continue
		}
		ref := ident.Key
		if ref == "" && ident.ID > 0 {
			ref = strconv.Itoa(ident.ID)
		}
		found = append(found, stagedSecret{Path: p, Ref: ref, Hits: hits, InTitle: titleHit(text, hits)})
	}
	sort.Slice(found, func(a, b int) bool { return found[a].Path < found[b].Path })
	return found, audited, nil
}

// shownPath is the path as it may be printed.
func (s stagedSecret) shownPath() string {
	if s.InTitle {
		return withheldPath(s.Path)
	}
	return s.Path
}
