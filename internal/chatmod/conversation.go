// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/gamelog"
	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/privacy"
)

// The shape of a conversation, as the service was trained and measured on it.
const (
	// MaxBefore and MaxAfter are the most messages before and after the marked one.
	MaxBefore = 3
	MaxAfter  = 2
	// Gap is the longest pause between two neighbours of one conversation.
	Gap = 5 * time.Minute
	// bufferSize is how many messages a conversation remembers: the marked one, three before it, two after it, and some
	// room for the checks that still wait for their later messages.
	bufferSize = 16
)

// Player is one person on the server at the moment of a message, as the instance knows them.
type Player struct {
	ID, Name, Team      string
	HWID, UUID, SteamID string
	// Restoring: the identifiers of this player are still to be read from the history (the panel started after he came).
	Restoring bool
	// Joined is when this visit began, as far as the panel knows (zero: it does not). Earlier are the names the player had
	// before in this visit; the text may still speak of him by one of them.
	Joined  time.Time
	Earlier []string
}

// Snapshot is everything the service needs of one chat message, taken by the instance under its own lock and handed over
// after the lock was released. The service never calls back into the instance.
type Snapshot struct {
	ServerID string
	At       time.Time
	Channel  string // gamelog.ChannelAll or gamelog.ChannelTeam
	Team     string // the team of the author
	PlayerID string
	Name     string
	Text     string
	// Players is everybody on the server at that moment (the author included).
	Players []Player
	// NamesUnknown: the instance has no list of the players of the server yet (it has not been read since it connected),
	// so the names to replace are not known and the message is not taken in.
	NamesUnknown bool
}

// author finds the writer among the players: only when the number carries that name (numbers are reused, and the
// panel may still have to learn who is behind a number) and has an identifier to be found by.
func (s Snapshot) author() (Player, bool) {
	for _, p := range s.Players {
		if p.ID != s.PlayerID {
			continue
		}
		if p.Name != s.Name || p.Restoring || !hasIdentifier(p) {
			return Player{}, false
		}
		return p, true
	}
	return Player{}, false
}

func hasIdentifier(p Player) bool {
	return nonBlank(p.UUID) || nonBlank(p.HWID) || nonBlank(p.SteamID)
}

func nonBlank(s string) bool {
	for _, c := range s {
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			return true
		}
	}
	return false
}

// message is one taken message in the memory of a conversation.
type message struct {
	checkID string
	at      time.Time
	name    string
	team    string
	text    string // after privacy.RedactText, the names still in it
	keys    []string
	// weak: the keys are those of a hardware id, because the person had neither a UUID nor a SteamID.
	weak bool
	// visit is the player number, the name and the start of the visit: the same text says it is the same visit of the same
	// person; known says the start of the visit was known.
	visit   string
	known   bool
	earlier []string
	// players are the names of everybody on the server at that message, each with the names he had before
	players []nameGroup
}

// conversation is the channel of one server (all), or of one team on it (team): the messages that belong together.
type conversation struct {
	server  string
	channel string
	team    string
	msgs    []*message
	// waiting are the checks that wait for their later messages, oldest first
	waiting []*message
}

type convKey struct{ server, channel, team string }

func keyOf(sn Snapshot) convKey {
	k := convKey{server: sn.ServerID, channel: sn.Channel}
	if sn.Channel == gamelog.ChannelTeam {
		k.team = sn.Team
	}
	return k
}

// around returns the messages that belong to the conversation of the marked one: from it outwards, a message belongs while
// it is at most Gap from its neighbour; at most MaxBefore before and MaxAfter after. more says whether the
// conversation is complete: two later messages are there, or the last one of it is Gap old at now.
func (c *conversation) around(target *message, now time.Time) (list []*message, complete bool) {
	idx := -1
	for i, m := range c.msgs {
		if m == target {
			idx = i
			break
		}
	}
	if idx < 0 {
		return []*message{target}, true
	}
	lo := idx
	for lo > 0 && idx-lo < MaxBefore && c.msgs[lo].at.Sub(c.msgs[lo-1].at) <= Gap {
		lo--
	}
	hi := idx
	for hi+1 < len(c.msgs) && hi-idx < MaxAfter && c.msgs[hi+1].at.Sub(c.msgs[hi].at) <= Gap {
		hi++
	}
	list = c.msgs[lo : hi+1]
	last := c.msgs[hi]
	return list, hi-idx >= MaxAfter || now.Sub(last.at) >= Gap
}

// wireMessage is a message of the request.
type wireMessage struct {
	Author  string `json:"author"`
	Seconds int    `json:"seconds"`
	Text    string `json:"text"`
	Target  bool   `json:"target,omitempty"`
}

// wireRequest is the body of POST /v1/checks. Nothing in it names a player, an identifier or the server.
type wireRequest struct {
	ID         string              `json:"id"`
	Source     string              `json:"source"`
	Channel    string              `json:"channel"`
	Messages   []wireMessage       `json:"messages"`
	AuthorKeys map[string][]string `json:"author_keys"`
}

// Message is a message as the review page shows it: the real name and the text with identifiers removed.
type Message struct {
	Name    string `json:"name"`
	Team    string `json:"team"`
	Text    string `json:"text"`
	Seconds int    `json:"seconds"`
	Target  bool   `json:"target,omitempty"`
	Author  int    `json:"author"`
}

// built is a request with what belongs to it.
type built struct {
	req     wireRequest
	body    []byte
	shown   []Message
	authors []authorKey
}

type authorKey struct {
	number int
	key    string
}

// person is one author of a request: the messages that are by the same person.
type person struct {
	number int
	// keys are what the request says of the person: the keys of the UUID and the SteamID, or only the key of the hardware id
	// of a person who has neither. All is every key of every message, whatever the request carries.
	keys   []string
	all    map[string]bool
	weak   bool
	visit  string
	known  bool
	names  []string
	member []*message
}

// sameStrong says whether two sets of keys of identifiers do not contradict each other: one holds the other (the same
// person with one more identifier known later), so a UUID and another UUID are two people.
func sameStrong(a, b []string) bool {
	in := func(x, y []string) bool {
		for _, k := range x {
			found := false
			for _, l := range y {
				found = found || k == l
			}
			if !found {
				return false
			}
		}
		return true
	}
	return in(a, b) || in(b, a)
}

// takes says whether the message is by this person: it has a key of the person (the same identifier says so), or it is
// the same visit under the same number and name without identifiers that contradict each other. A hardware id never joins
// a person who has a UUID or SteamID unless the visit is known to be the same, and two people never share more than the two
// keys the service takes.
func (p *person) takes(m *message) bool {
	shares := false
	for _, k := range m.keys {
		shares = shares || p.all[k]
	}
	sameVisit := m.visit == p.visit && p.visit != ""
	switch {
	case m.weak && p.weak:
		return shares || sameVisit && m.known && p.known
	case m.weak != p.weak:
		return sameVisit && m.known && p.known
	}
	if shares {
		return len(unionKeys(p.keys, m.keys)) <= 2
	}
	return sameVisit && sameStrong(p.keys, m.keys) && len(unionKeys(p.keys, m.keys)) <= 2
}

func unionKeys(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, k := range b {
		found := false
		for _, o := range out {
			found = found || o == k
		}
		if !found {
			out = append(out, k)
		}
	}
	return out
}

// add takes a message into the person. The keys that go to the service are those of the identifiers (UUID, SteamID); the
// key of a hardware id goes only when the person has nothing else, so it never stands beside another key.
func (p *person) add(m *message) {
	p.member = append(p.member, m)
	for _, k := range m.keys {
		p.all[k] = true
	}
	switch {
	case p.weak && !m.weak:
		p.keys, p.weak = append([]string(nil), m.keys...), false
	case p.weak == m.weak:
		p.keys = unionKeys(m.keys, p.keys)
	}
	p.names = append(append(p.names, m.name), m.earlier...)
}

// build makes the request of the marked message and the list in which a person reads it. It keeps no player name,
// no identifier and no real server name in the request.
func build(source string, list []*message, target *message, channel string) built {
	var (
		people  []*person
		out     built
		which   = make([]*person, len(list))
		others  []nameGroup
		authors []authorNames
	)
	out.req = wireRequest{ID: target.checkID, Source: source, Channel: channel, AuthorKeys: map[string][]string{}}
	for i, m := range list {
		var p *person
		for _, q := range people {
			if q.takes(m) {
				p = q
				break
			}
		}
		if p == nil {
			p = &person{number: len(people) + 1, all: map[string]bool{}, weak: m.weak, visit: m.visit, known: m.known}
			people = append(people, p)
		}
		p.add(m)
		which[i] = p
		others = append(others, m.players...)
		others = append(others, append(nameGroup{m.name}, m.earlier...))
	}
	for _, p := range people {
		authors = append(authors, authorNames{p.number, p.names})
		out.req.AuthorKeys[strconv.Itoa(p.number)] = p.keys
		for _, k := range p.keys {
			out.authors = append(out.authors, authorKey{p.number, k})
		}
	}
	rep := newReplacerGroups(authors, others)
	for i, m := range list {
		n := which[i].number
		sec := int(math.Round(m.at.Sub(target.at).Seconds()))
		text := cutRunes(rep.replace(m.text), maxText)
		out.req.Messages = append(out.req.Messages, wireMessage{Author: strconv.Itoa(n), Seconds: sec, Text: text, Target: m == target})
		out.shown = append(out.shown, Message{Name: m.name, Team: m.team, Text: m.text, Seconds: sec, Target: m == target, Author: n})
	}
	out.body, _ = json.Marshal(out.req)
	return out
}

// newMessage makes the memory of one taken message.
func newMessage(id string, sn Snapshot, p Player, k *privacy.Keyer) *message {
	m := &message{
		checkID: id, at: sn.At, name: sn.Name, team: sn.Team,
		text: privacy.RedactText(cutRunes(cutKnown(sn.Text, sn.Players), maxText)), keys: k.AuthorKeys(p.UUID, p.HWID, p.SteamID),
		weak:  k.AuthorKey(privacy.KindUUID, p.UUID) == "" && k.AuthorKey(privacy.KindSteam, p.SteamID) == "",
		visit: sn.PlayerID + "\x00" + sn.Name + "\x00" + strconv.FormatInt(p.Joined.UnixNano(), 10), known: !p.Joined.IsZero(),
		earlier: p.Earlier,
	}
	m.players = make([]nameGroup, 0, len(sn.Players))
	for _, q := range sn.Players {
		m.players = append(m.players, append(nameGroup{q.Name}, q.Earlier...))
	}
	return m
}

// minKnown is the length from which a known identifier is looked for in a text.
const minKnown = 8

// cutKnown replaces the identifiers of the players on the server in a text. The patterns of privacy.RedactText find the
// usual shapes only, and a hardware id is any text the client sends. It has to be long enough and to hold a digit: else a
// player could choose an insult as his hardware id, and the insult would vanish from the chat the service sees.
func cutKnown(text string, players []Player) string {
	rs := []rune(text)
	low := foldRunes(rs)
	for _, p := range players {
		for _, id := range [...]struct{ kind, value string }{{privacy.KindHWID, p.HWID}, {privacy.KindUUID, p.UUID}, {privacy.KindSteam, p.SteamID}} {
			v := foldRunes([]rune(strings.TrimSpace(id.value)))
			if len(v) < minKnown || len(v) > len(low) || !slices.ContainsFunc(v, unicode.IsDigit) {
				continue
			}
			tag := []rune("[" + id.kind + "]")
			for i := 0; i+len(v) <= len(low); {
				if !slices.Equal(low[i:i+len(v)], v) {
					i++
					continue
				}
				rs, low = slices.Replace(rs, i, i+len(v), tag...), slices.Replace(low, i, i+len(v), tag...)
				i += len(tag)
			}
		}
	}
	return string(rs)
}

// foldRunes folds rune by rune, so that a place in the result is the same place in the text.
func foldRunes(rs []rune) []rune {
	out := make([]rune, len(rs))
	for i, r := range rs {
		out[i] = fold(r)
	}
	return out
}
