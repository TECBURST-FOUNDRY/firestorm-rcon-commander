// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// Command gameserver is the simulated game server of the browser test (scripts/browsertest): the fake RCON server of the
// Go tests with players who join once the commander is connected, and who are gone after a kick. The test reads over
// HTTP which commands arrived. It is part of no program, image or release.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/TECBURST-FOUNDRY/firestorm-rcon-commander/internal/rcon/rcontest"
)

type player struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Team  string `json:"team"`
	Score int    `json:"score"`
	IP    string `json:"ip"`
	HWID  string `json:"hwid"`
	UUID  string `json:"uuid"`
}

func (p player) who() string { return p.Team + "," + p.ID + "," + p.Name }

type game struct {
	srv     *rcontest.Server
	waiting []player // who joins after the first look at the player list

	mu      sync.Mutex
	present []player
}

func (g *game) handle(cmd string) ([][]string, string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	verb, rest, _ := strings.Cut(cmd, " ")
	switch verb {
	case "ClientVarList":
		rows := [][]string{{"ID", "Name", "Team", "Ping", "Score", "Kills", "Deaths", "KDR", "Credits", "IP", "Admin"}}
		for _, p := range g.present {
			rows = append(rows, []string{p.ID, p.Name, p.Team, "40", strconv.Itoa(p.Score), "3", "2", "1.5", "500", p.IP, "None"})
		}
		for _, p := range g.waiting { // the lines are those of internal/gamelog/testdata/lines.txt
			g.srv.Emit("PLAYER", "Enter;", p.who(), "from", p.IP, "hwid", "", "nosteam", "UUID", "")
			g.srv.Emit("PLAYER", "HWID;", "player", p.who(), "hwid", p.HWID, "UUID", p.UUID)
		}
		g.present, g.waiting = append(g.present, g.waiting...), nil
		return rows, ""
	case "GameInfo":
		return [][]string{{"PlayerLimit", "40"}}, ""
	case "ServerInfo":
		return [][]string{{"Name", "Simulated", "Level", "CNC-Field", "Bots", "0"}}, ""
	case "Rotation":
		return [][]string{{"CNC-Field"}}, ""
	case "Kick", "ForceKick":
		id, _, _ := strings.Cut(strings.TrimPrefix(rest, "pid"), " ")
		for i, p := range g.present {
			if p.ID == id {
				g.present = append(g.present[:i:i], g.present[i+1:]...)
				g.srv.Emit("PLAYER", "Exit;", p.who())
				break
			}
		}
	}
	return nil, ""
}

func main() {
	rcon := flag.String("rcon", "127.0.0.1:0", "address of the game server; its password is in RCON_PASSWORD")
	web := flag.String("http", "127.0.0.1:0", "address of /commands (what arrived, in order) and /manifest.json (the newest version of the game)")
	file := flag.String("players", "players.json", "the players who join")
	flag.Parse()
	g := &game{}
	raw, err := os.ReadFile(*file)
	if err == nil {
		err = json.Unmarshal(raw, &g.waiting)
	}
	if err != nil {
		log.Fatal(err)
	}
	if g.srv, err = rcontest.Listen(*rcon, os.Getenv("RCON_PASSWORD")); err != nil {
		log.Fatal(err)
	}
	g.srv.SetHandler(g.handle)
	http.HandleFunc("GET /commands", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(append([]string{}, g.srv.Commands()...))
	})
	http.HandleFunc("GET /manifest.json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"game":{"version_number":18775,"version_name":"Release 1.0.1250"}}`))
	})
	log.Fatal(http.ListenAndServe(*web, nil))
}
