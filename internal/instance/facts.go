// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

package instance

// factsFrom picks display values from the cached ServerInfo and GameInfo
// pairs (keys as the game sends them): ServerInfo has Name, Level, Bots;
// GameInfo has PlayerLimit.
func factsFrom(info, game map[string]string) (name, mapName string, maxPlayers, bots int) {
	name = info["Name"]
	mapName = info["Level"]
	maxPlayers = atoi(game["PlayerLimit"])
	bots = atoi(info["Bots"])
	return
}
