package claim

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// transfer records the complete removal and enough information to rebuild the import.
type transfer struct {
	Type       string            `json:"type"`
	To         string            `json:"to"`
	IDs        map[string]string `json:"ids"`
	Author     Author            `json:"author"`
	RecordedAt time.Time         `json:"recorded_at"`
}

// event holds one original claim or decision in an import.
type event struct {
	Claim    *Claim    `json:"claim,omitempty"`
	Decision *decision `json:"decision,omitempty"`
}

// entry presents an imported event to the ordinary fold.
func (e event) entry() entry {
	if e.Claim != nil {
		return entry{Type: typeClaim, Claim: *e.Claim}
	}
	d := e.Decision
	return entry{Type: typeDecision, ClaimID: d.ClaimID, Outcome: d.Outcome, Claim: Claim{Author: d.Author, RecordedAt: d.RecordedAt}}
}

// Refile moves whole connected chains, preserving history. Name every live
// and pending member. The result maps every old id to its id in to.
func (s *Store) Refile(from, to Namespace, ids []string, user string) (map[string]string, error) {
	return s.refile(from, to, ids, user, false)
}

// CheckRefile plans the same move without creating files or finishing transfers.
func (s *Store) CheckRefile(from, to Namespace, ids []string, user string) (map[string]string, error) {
	return s.refile(from, to, ids, user, true)
}

// refile holds opening before either log lock so a missing destination stays
// absent until the entire move has passed validation.
func (s *Store) refile(from, to Namespace, ids []string, user string, check bool) (map[string]string, error) {
	if s.readOnly {
		return nil, ErrReadOnly
	}
	if strings.TrimSpace(user) == "" {
		return nil, invalid("only a user refiles")
	}
	if from == to {
		return nil, invalid("refile from %s to itself", from)
	}
	if err := from.valid(); err != nil {
		return nil, err
	}
	if err := to.valid(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return map[string]string{}, nil
	}
	s.opening.Lock()
	defer s.opening.Unlock()
	batch := opening{s: s, readOnly: check}
	defer batch.close()
	src, err := batch.load(from, false)
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, invalid("%s holds no claim %s", from, ids[0])
	}
	dst, err := batch.load(to, false)
	if err != nil {
		return nil, err
	}
	unlock := lockLogs(src, dst)
	defer unlock()
	set, err := src.chain(ids, to)
	if err != nil {
		return nil, err
	}
	result := map[string]string{}
	for id := range set {
		if src.status[id] == refiled {
			_, result[id], _ = strings.Cut(src.by[id], "#")
			delete(set, id)
		}
	}
	if len(set) == 0 {
		if !check {
			if err := batch.publish(src, dst); err != nil {
				return nil, err
			}
		}
		return result, nil
	}
	moved, events, line, err := src.importLine(to, set)
	if err != nil {
		return nil, err
	}
	m := transfer{typeRefile, to.String(), moved, Author{Kind: User, ID: user}, src.now()}
	out, err := moveLine(m)
	if err != nil {
		return nil, err
	}
	if !check {
		if dst == nil {
			dst, err = batch.load(to, true)
			if err != nil {
				return nil, err
			}
			dst.mu.Lock()
			defer dst.mu.Unlock()
		}
		if err := batch.publish(src, dst); err != nil {
			return nil, err
		}
		if err := src.writeLine(typeRefile, out); err != nil {
			return nil, err
		}
		src.markMoved(m)
		src.move = &m // until the import is written; the next refile from src retries it
		old := src.snap.Load()
		src.snap.Store(&snapshot{live: remaining(old.live, set), proposals: remaining(old.proposals, set)})
		if err := dst.receive(events, line); err != nil {
			return nil, err
		}
		src.move = nil
	}
	for old, id := range moved {
		result[old] = id
	}
	return result, nil
}

// lockLogs takes both write locks in namespace order.
func lockLogs(a, b *nsLog) func() {
	if b == nil {
		a.mu.Lock()
		return a.mu.Unlock
	}
	if a.ns.String() > b.ns.String() {
		a, b = b, a
	}
	a.mu.Lock()
	b.mu.Lock()
	return func() { b.mu.Unlock(); a.mu.Unlock() }
}

// chain keeps only the undirected links between passes over the log.
func (l *nsLog) chain(ids []string, to Namespace) (map[string]string, error) {
	set := make(map[string]string, len(ids))
	for _, id := range ids {
		switch l.status[id] {
		case 0:
			return nil, invalid("%s holds no claim %s", l.ns, id)
		case refiled:
			name, _, _ := strings.Cut(l.by[id], "#")
			if name != to.String() {
				return nil, invalid("claim %s was refiled to %s", id, name)
			}
		}
		set[id] = ""
	}
	links := map[string][]string{}
	err := l.scan(false, selectEntries(nil), func(e entry) error {
		if e.Type != typeClaim {
			return nil
		}
		link := func(id string) {
			links[e.ID] = append(links[e.ID], id)
			links[id] = append(links[id], e.ID)
		}
		for _, id := range e.Supersedes {
			link(id)
		}
		for _, id := range e.Challenges {
			link(id)
		}
		if e.Retracted != "" {
			link(e.Retracted)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	queue := slices.Clone(ids)
	var missing []string
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, other := range links[id] {
			if _, seen := set[other]; seen {
				continue
			}
			if l.status[other] == live || l.status[other] == pending {
				missing = append(missing, other)
			}
			set[other] = ""
			queue = append(queue, other)
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, invalid("refile the whole chain: missing %s", strings.Join(missing, ", "))
	}
	return set, nil
}

// importLine builds the import of the claims ids names and their decisions.
// It returns each old id with its new id and leaves ids unchanged. It renames
// in log order, so each link names a claim it already renamed.
func (l *nsLog) importLine(to Namespace, ids map[string]string) (map[string]string, []event, []byte, error) {
	renamed := maps.Clone(ids)
	var events []event
	err := l.scan(false, selectEntries(ids), func(e entry) error {
		switch e.Type {
		case typeClaim:
			if _, ok := renamed[e.ID]; !ok {
				return nil
			}
			c := e.Claim
			c.RefiledFrom = c.ID
			for i, id := range c.Supersedes {
				c.Supersedes[i] = renamed[id]
			}
			for i, id := range c.Challenges {
				c.Challenges[i] = renamed[id]
			}
			c.Retracted = renamed[c.Retracted]
			c.ID = contentID(to, c)
			renamed[e.ID] = c.ID
			events = append(events, event{Claim: &c})
		case typeDecision:
			if id, ok := renamed[e.ClaimID]; ok {
				events = append(events, event{Decision: &decision{id, e.Outcome, e.Author, e.RecordedAt}})
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	line, err := moveLine(struct {
		Type   string  `json:"type"`
		Events []event `json:"events"`
	}{typeImport, events})
	return renamed, events, line, err
}

// moveLine checks the exact encoded size, including the scanner's newline.
func moveLine(v any) ([]byte, error) {
	line, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("claim: encode refile: %w", err)
	}
	if len(line) >= maxLine {
		return nil, invalid("refile exceeds the 16 MiB log line limit")
	}
	return append(line, '\n'), nil
}

// remaining filters a published slice without modifying it.
func remaining(cs []Claim, ids map[string]string) []Claim {
	var kept []Claim
	for _, c := range cs {
		if _, ok := ids[c.ID]; !ok {
			kept = append(kept, c)
		}
	}
	return kept
}

// markMoved redirects history as well as current claims.
func (l *nsLog) markMoved(m transfer) {
	for id, newID := range m.IDs {
		l.status[id] = refiled
		l.by[id] = m.To + "#" + newID
	}
}

// receive publishes the entire import in one snapshot.
func (l *nsLog) receive(events []event, line []byte) error {
	if err := l.writeLine(typeImport, line); err != nil {
		return err
	}
	added, err := l.fold(func(apply func(entry)) error {
		for _, e := range events {
			apply(e.entry())
		}
		return nil
	})
	if err != nil {
		return err
	}
	next := *l.snap.Load()
	next.live = append(next.live, added.live...)
	next.proposals = append(next.proposals, added.proposals...)
	l.snap.Store(&next)
	return nil
}

// finish repairs a missing import. One id in any standing proves the
// complete line arrived, even if the destination later refiled it again.
func (l *nsLog) finish(dst *nsLog, m transfer) error {
	if err := dst.repairTail(); err != nil {
		return err
	}
	for _, id := range m.IDs {
		if dst.status[id] != 0 {
			return nil
		}
		break
	}
	_, events, line, err := l.importLine(dst.ns, m.IDs)
	if err != nil {
		return err
	}
	return dst.receive(events, line)
}

// selectEntries decodes only links on the first pass and selected bodies
// on the second. An earlier import is itself one bounded line.
func selectEntries(ids map[string]string) func([]byte, *entry) error {
	return func(line []byte, e *entry) error {
		var h struct {
			Type       string   `json:"type"`
			ID         string   `json:"id"`
			ClaimID    string   `json:"claim_id"`
			Supersedes []string `json:"supersedes"`
			Challenges []string `json:"challenges"`
			Retracted  string   `json:"retracted"`
		}
		if err := json.Unmarshal(line, &h); err != nil {
			return err
		}
		_, claim := ids[h.ID]
		_, decision := ids[h.ClaimID]
		if h.Type == typeImport || claim || decision {
			return decodeEntry(line, e)
		}
		e.Type = h.Type
		e.Claim = Claim{ID: h.ID, Supersedes: h.Supersedes, Challenges: h.Challenges, Retracted: h.Retracted}
		return nil
	}
}
