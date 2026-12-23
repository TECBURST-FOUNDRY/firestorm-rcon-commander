// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package chatmod

import (
	"encoding/json"
	"math"
	"strconv"
	"time"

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
	// players are the names of everybody on the server at that message
	players []string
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

// build makes the request of the marked message and the list in which a person reads it. It keeps no player name,
// no identifier and no real server name in the request.
func build(source string, list []*message, target *message, channel string) built {
	var (
		numbers = map[string]int{} // the first key of a person -> the number in this request
		authors []nameNumber
		names   []string
		out     built
	)
	out.req = wireRequest{ID: target.checkID, Source: source, Channel: channel, AuthorKeys: map[string][]string{}}
	for _, m := range list {
		first := m.keys[0]
		n, ok := numbers[first]
		if !ok {
			n = len(numbers) + 1
			numbers[first] = n
			authors = append(authors, nameNumber{m.name, n})
			out.req.AuthorKeys[strconv.Itoa(n)] = m.keys
			for _, k := range m.keys {
				out.authors = append(out.authors, authorKey{n, k})
			}
		}
		names = append(names, m.players...)
		names = append(names, m.name)
	}
	rep := newReplacer(authors, names)
	for _, m := range list {
		n := numbers[m.keys[0]]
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
		text: privacy.RedactText(cutRunes(sn.Text, maxText)), keys: k.AuthorKeys(p.UUID, p.HWID, p.SteamID),
	}
	m.players = make([]string, 0, len(sn.Players))
	for _, q := range sn.Players {
		m.players = append(m.players, q.Name)
	}
	return m
}
