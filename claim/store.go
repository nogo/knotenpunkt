package claim

import (
	"fmt"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Namespace is where a claim lives: an org, and optionally one engagement in
// it. It is a confidentiality boundary. An engagement reads its own claims and
// its org's claims; an org reads only its own; nothing reads a sibling.
type Namespace struct {
	Org        string
	Engagement string
}

var slug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// ParseNamespace reads "org" or "org/engagement". On error it returns the
// zero Namespace, which every Store method refuses.
func ParseNamespace(s string) (Namespace, error) {
	org, eng, nested := strings.Cut(s, "/")
	ns := Namespace{Org: org, Engagement: eng}
	if nested && eng == "" {
		return Namespace{}, invalid("namespace %q ends with a slash", s)
	}
	if err := ns.valid(); err != nil {
		return Namespace{}, err
	}
	return ns, nil
}

// String is "org" or "org/engagement".
func (ns Namespace) String() string {
	if ns.Engagement == "" {
		return ns.Org
	}
	return ns.Org + "/" + ns.Engagement
}

func (ns Namespace) valid() error {
	if !slug.MatchString(ns.Org) {
		return invalid("namespace org %q is not lowercase letters, digits and dashes", ns.Org)
	}
	if ns.Engagement != "" && !slug.MatchString(ns.Engagement) {
		return invalid("namespace engagement %q is not lowercase letters, digits and dashes", ns.Engagement)
	}
	return nil
}

// readable is the namespaces ns reads, its own first.
func (ns Namespace) readable() []Namespace {
	if ns.Engagement == "" {
		return []Namespace{ns}
	}
	return []Namespace{ns, {Org: ns.Org}}
}

// CiteSystem is the Source.System of a claim that cites a claim in another
// namespace. Its Ref is "<namespace>#<id>"; Cite builds it.
const CiteSystem = "knotenpunkt"

// Cite is the source for a new claim that carries a fact across namespaces.
// The cited claim must be live when the new claim is appended.
func Cite(ns Namespace, id string) *Source {
	return &Source{System: CiteSystem, Ref: ns.String() + "#" + id}
}

// Store is the claim layer of one vault: every namespace in it. How claims are
// laid out on disk is the store's own business; callers name a namespace.
// Reading takes no lock once a namespace is open.
type Store struct {
	dir      string
	readOnly bool // OpenStoreReadOnly: never creates or writes

	opening sync.Mutex // serialises opening a namespace
	logs    sync.Map   // Namespace -> *nsLog; an entry is never replaced
}

// OpenStore opens the vault's claims in dir, creating dir if missing.
func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("claim: open store: %w", err)
	}
	return &Store{dir: dir}, nil
}

// OpenStoreReadOnly opens the claims in dir for reading beside a process that
// writes them. It creates nothing, and every write returns ErrReadOnly. A
// namespace is read once, when a call first names it: open a new Store to see
// later writes.
func OpenStoreReadOnly(dir string) (*Store, error) {
	if _, err := os.Stat(dir); err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("claim: open store: %w", err)
	}
	return &Store{dir: dir, readOnly: true}, nil
}

// Close closes every open namespace.
func (s *Store) Close() error {
	s.opening.Lock()
	defer s.opening.Unlock()
	var first error
	for ns, l := range s.logs.Range {
		if err := l.(*nsLog).Close(); err != nil && first == nil {
			first = err
		}
		s.logs.Delete(ns)
	}
	return first
}

// path keeps an org's own claims in "_org.jsonl", which no engagement slug can
// be, so an org and its engagements share one directory.
func (s *Store) path(ns Namespace) string {
	name := "_org"
	if ns.Engagement != "" {
		name = ns.Engagement
	}
	return filepath.Join(s.dir, ns.Org, name+".jsonl")
}

// log returns the namespace's log. With create false, a namespace that has no
// claims yet returns nil, so reading never creates files.
func (s *Store) log(ns Namespace, create bool) (*nsLog, error) {
	if err := ns.valid(); err != nil {
		return nil, err
	}
	if l, ok := s.logs.Load(ns); ok {
		return l.(*nsLog), nil
	}
	s.opening.Lock()
	defer s.opening.Unlock()
	if l, ok := s.logs.Load(ns); ok {
		return l.(*nsLog), nil
	}
	path := s.path(ns)
	if _, err := os.Stat(path); os.IsNotExist(err) && (!create || s.readOnly) {
		return nil, nil
	}
	if !s.readOnly {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("claim: open %s: %w", ns, err)
		}
	}
	l, err := openNSLog(path, ns, s.readOnly)
	if err != nil {
		return nil, err
	}
	s.logs.Store(ns, l)
	return l, nil
}

// Append checks c and writes it to ns. Supersedes, Retracted and Challenges
// name claims in ns itself. A claim whose source is a Cite must cite a live
// claim in this store. A claim whose Namespace is set must name ns. The id is
// the hash of ns and the content, so appending the same claim again writes
// nothing: it returns the claim as recorded while it is live or pending, and
// a *HistoryError (ErrHistory) once it is history. To state a fact again after a retraction,
// give it a new AsOf. It returns the claim as recorded.
func (s *Store) Append(ns Namespace, c Claim) (Claim, error) {
	if c.Namespace != (Namespace{}) && c.Namespace != ns {
		return Claim{}, invalid("claim is from %s, not %s", c.Namespace, ns)
	}
	var check func() error
	if c.Source != nil && c.Source.System == CiteSystem {
		ref := c.Source.Ref
		check = func() error { return s.checkCite(ref) }
	}
	if s.readOnly {
		return Claim{}, ErrReadOnly
	}
	l, err := s.log(ns, true)
	if err != nil {
		return Claim{}, err
	}
	got, err := l.Append(c, check)
	if err != nil {
		return Claim{}, err
	}
	got.Namespace = ns
	return got, nil
}

// Check is why Append would refuse c in ns, nil when Append would take it, or
// return it as a retry. It writes nothing and creates nothing. Reach for it to
// tell a proposer what is wrong before anything is recorded.
func (s *Store) Check(ns Namespace, c Claim) error {
	if c.Namespace != (Namespace{}) && c.Namespace != ns {
		return invalid("claim is from %s, not %s", c.Namespace, ns)
	}
	var check func() error
	if c.Source != nil && c.Source.System == CiteSystem {
		ref := c.Source.Ref
		check = func() error { return s.checkCite(ref) }
	}
	l, err := s.log(ns, false)
	if err != nil {
		return err
	}
	if l != nil {
		return l.Check(c, check)
	}
	if id := contentID(ns, c); c.ID != "" && c.ID != id {
		return invalid("id %q is not the hash of the claim's content", c.ID)
	}
	if err := validClaim(c, func(string) bool { return false }); err != nil {
		return err
	}
	if check != nil {
		return check()
	}
	return nil
}

// Lookup finds the claim id in ns itself, not in its org: its body while it is
// live or pending, and where it stands. ok is false for an id ns never held.
func (s *Store) Lookup(ns Namespace, id string) (Claim, Standing, bool, error) {
	l, err := s.log(ns, false)
	if err != nil || l == nil {
		return Claim{}, Standing{}, false, err
	}
	c, st, ok := l.Lookup(id)
	if ok && (st.Live || st.Pending) {
		c.Namespace = ns
	}
	return c, st, ok, nil
}

func (s *Store) checkCite(ref string) error {
	name, id, ok := strings.Cut(ref, "#")
	if !ok || id == "" {
		return invalid("cite %q is not <namespace>#<id>", ref)
	}
	ns, err := ParseNamespace(name)
	if err != nil {
		return err
	}
	l, err := s.log(ns, false)
	if err != nil {
		return err
	}
	if l == nil || !slices.ContainsFunc(l.Live(), func(c Claim) bool { return c.ID == id }) {
		return invalid("cite %q names no live claim", ref)
	}
	return nil
}

// Confirm makes the proposal id in ns live. user names the person who
// confirms; only a person confirms, never a model or a job.
func (s *Store) Confirm(ns Namespace, id, user string) error {
	return s.decide(ns, decision{ClaimID: id, Outcome: confirmOutcome, Author: Author{Kind: User, ID: user}})
}

// Reject settles the proposal id in ns for good: it never becomes live.
func (s *Store) Reject(ns Namespace, id, user string) error {
	return s.decide(ns, decision{ClaimID: id, Outcome: rejectOutcome, Author: Author{Kind: User, ID: user}})
}

func (s *Store) decide(ns Namespace, d decision) error {
	if s.readOnly {
		return ErrReadOnly
	}
	l, err := s.log(ns, false)
	if err != nil {
		return err
	}
	if l == nil {
		return invalid("claim %q is not a pending proposal", d.ClaimID)
	}
	return l.Decide(d)
}

// Live returns the live claims ns reads: its own, then its org's, each in the
// order it became live and marked with the namespace it lives in. The error
// is only for opening the namespaces; ranging cannot fail. Reading takes no
// lock: a loop sees the claims as they were when it began, and may append or
// confirm meanwhile. Never change a claim's slices: they are shared.
func (s *Store) Live(ns Namespace) (iter.Seq[Claim], error) {
	var logs [2]*nsLog
	names := ns.readable()
	for i, r := range names {
		l, err := s.log(r, false)
		if err != nil {
			return nil, err
		}
		logs[i] = l
	}
	return func(yield func(Claim) bool) {
		var trees [2][]Claim
		for i, l := range logs {
			if l != nil {
				trees[i] = l.Live()
			}
		}
		for i, tree := range trees {
			for _, c := range tree {
				c.Namespace = names[i]
				if !yield(c) {
					return
				}
			}
		}
	}, nil
}

// Proposals returns the claims in ns itself that wait for a decision, in log
// order. Like Live, it takes no lock.
func (s *Store) Proposals(ns Namespace) (iter.Seq[Claim], error) {
	l, err := s.log(ns, false)
	if err != nil {
		return nil, err
	}
	return func(yield func(Claim) bool) {
		if l == nil {
			return
		}
		for _, c := range l.Proposals() {
			c.Namespace = ns
			if !yield(c) {
				return
			}
		}
	}, nil
}

// Recall ranks the live claims ns reads against text: best first, at most
// limit, leaving out the ids in exclude.
func (s *Store) Recall(ns Namespace, text string, limit int, exclude ...string) ([]Match, error) {
	live, err := s.Live(ns)
	if err != nil {
		return nil, err
	}
	return recall(live, text, limit, exclude...), nil
}

// RecallClaim recalls candidates for c in ns, leaving out what c supersedes or
// challenges. c need not be appended.
func (s *Store) RecallClaim(ns Namespace, c Claim, limit int) ([]Match, error) {
	exclude := append(append([]string(nil), c.Supersedes...), c.Challenges...)
	return s.Recall(ns, c.Text, limit, exclude...)
}

// Refile moves the live and pending claims ids from one namespace to another,
// for claims the owner filed in the wrong place. It returns each old id with
// its new id. In to a claim keeps everything but its id, which is the hash in
// to; a confirmed claim stays confirmed, a proposal stays pending. Links
// between the moved claims point to the new ids; a claim that links to one
// outside ids is refused, and the error names the missing ids. In from the
// claims leave the live set and the proposals, and Lookup answers Refiled with
// "<namespace>#<id>". Unlike Cite, no copy stays behind.
//
// Every claim is written to to first, then from learns of each. A crash
// between the two is mended by calling Refile again: a claim already in to is
// not written twice, and from gets the records it lacks. Only a user refiles.
func (s *Store) Refile(from, to Namespace, ids []string, user string) (map[string]string, error) {
	if s.readOnly {
		return nil, ErrReadOnly
	}
	if strings.TrimSpace(user) == "" {
		return nil, invalid("only a user refiles")
	}
	if from == to {
		return nil, invalid("refile from %s to itself", from)
	}
	if err := to.valid(); err != nil {
		return nil, err
	}
	src, err := s.log(from, false)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	var claims []Claim
	var nLive int
	var done map[string]string
	unknown := slices.Sorted(maps.Keys(set))
	if src != nil {
		claims, nLive, done, unknown = src.held(set)
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, invalid("%s holds no live or pending claim %s", from, strings.Join(unknown, ", "))
	}
	result := make(map[string]string, len(set))
	for id, dest := range done {
		name, newID, _ := strings.Cut(dest, "#")
		if name != to.String() {
			return nil, invalid("claim %s was refiled to %s", id, name)
		}
		result[id] = newID
	}
	if missing := linksOutside(claims, set); len(missing) > 0 {
		return nil, invalid("claims link to %s, which are not in the set: refile the whole chain", strings.Join(missing, ", "))
	}

	for i, c := range claims {
		old := c.ID
		c.ID, c.Namespace = "", Namespace{}
		c.Supersedes = renamed(c.Supersedes, result)
		c.Challenges = renamed(c.Challenges, result)
		if c.Retracted != "" {
			c.Retracted = result[c.Retracted]
		}
		got, err := s.Append(to, c)
		if err != nil {
			return nil, fmt.Errorf("claim: refile %s to %s: %w", old, to, err)
		}
		// A proposer's claim is written as a proposal; a crash may leave it so.
		if _, st, _, _ := s.Lookup(to, got.ID); i < nLive && st.Pending {
			if err := s.Confirm(to, got.ID, user); err != nil {
				return nil, fmt.Errorf("claim: refile %s to %s: %w", old, to, err)
			}
		}
		result[old] = got.ID
	}
	for _, c := range claims {
		if err := src.Refile(c.ID, to.String()+"#"+result[c.ID], user); err != nil {
			return nil, fmt.Errorf("claim: refile %s from %s: %w", c.ID, from, err)
		}
	}
	return result, nil
}

// linksOutside lists the ids that claims link to and set does not hold.
func linksOutside(claims []Claim, set map[string]bool) []string {
	missing := map[string]bool{}
	for _, c := range claims {
		for _, id := range slices.Concat(c.Supersedes, c.Challenges, []string{c.Retracted}) {
			if id != "" && !set[id] {
				missing[id] = true
			}
		}
	}
	return slices.Sorted(maps.Keys(missing))
}

// renamed returns ids with each id replaced by its new id.
func renamed(ids []string, newID map[string]string) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = newID[id]
	}
	return out
}
