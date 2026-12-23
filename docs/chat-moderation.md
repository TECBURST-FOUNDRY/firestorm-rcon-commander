<!--
SPDX-License-Identifier: AGPL-3.0-only
Copyright (C) 2026 TECBURST and contributors
-->
# Chat moderation (optional)

Chat moderation lets a **scoring service that you run yourself** read what players write in the chat and say which messages
a person should look at (insults, spam). People with the right to do so see those messages in the commander and decide:
abuse, spam, neither, or cannot tell. **A score never punishes anybody.** The commander kicks, mutes and bans nobody because
of one; it only shows the message to a person, and the person acts or does not.

- **It is optional and off.** A fresh installation, and every installation after an update, does nothing of this until an
  administrator switches it on and enters an address and a key. Everything else in the commander works the same without it.
- **It needs a service.** The commander does not score anything itself. Below is what the service has to offer (an HTTP
  interface of five requests), complete enough to write one.
- **It sends player data.** Read [what leaves the program](#what-leaves-the-program-and-what-never-does) and
  [your duties](#your-duties) before you switch it on.

Where it is in the interface: **Administration, Chat moderation** (address, key, test, state, switch, resend, discard) and, for
people with the permission, **Chat moderation** in the main menu (the messages to decide on). The routes are in
[api.md](api.md), *Chat moderation*; what the commander stores about players in general is in [player-data.md](player-data.md).

## Who may do what

| Permission | What it allows |
|---|---|
| `settings.manage` (all servers) | Change the settings, test the connection, resend deletions, discard undecided messages |
| `chat.review` (per server, needs `log.view` there) | See the flagged messages of the server and decide on them |
| `players.erase` (all servers, Super admin) | Remove a person's data, at the service too (below) |

`chat.review` is part of the built-in roles **Moderator**, **Admin** and **Super admin**, not of **Viewer**. The built-in roles
are not stored in the database: after an update that brings this feature, everybody who holds one of those roles has
`chat.review` on the servers of their binding at once. That does nothing while the feature is off, and a person who already
reads the chat (`log.view`) sees nothing more than before until you switch it on; if you do not want somebody to see the
messages, give them a custom role without `chat.review`. Custom roles never get it by themselves.

## What the service must offer

The commander is the client. The address you enter is the base; the commander adds the paths below to it (a service behind a
prefix such as `https://host/moderation` works). The address is `https`, or `http` to this computer only (`localhost`,
`127.0.0.1`, `::1`); it has no user name, no query and no fragment. **No redirect is ever followed**, and the key is sent to the
saved address only. Every request carries `Authorization: Bearer <key>` and `Accept: application/json`; bodies are JSON with
`Content-Type: application/json`. A request is cancelled after 30 seconds and an answer is read up to 1 MiB.

A key belongs to a **client name** (the service keeps the checks of one client apart from those of another). The commander asks
for the name first and remembers it.

### `GET /v1/status`

`200` with `{"client": "<name>", "context_ready": true|false}`. `client` is the name of the key's owner and must not be empty;
`context_ready` says whether the service can already score with the messages around the marked one (a model that still loads
says `false`). Other fields are ignored. The commander asks this before anything else, every five minutes while it is stopped,
and after every save.

### `POST /v1/checks`: take a message in and score it

```json
{
  "id": "5d3c0e2a-6a53-4a0e-9f4b-0c7d2b9a8e11",
  "source": "s-3f9a1c7d52b04e68",
  "channel": "all",
  "messages": [
    { "author": "1", "seconds": -42, "text": "anyone up for a round?" },
    { "author": "2", "seconds": -10, "text": "sure, @1" },
    { "author": "1", "seconds": 0, "text": "you are all @2 hopeless", "target": true },
    { "author": "3", "seconds": 12, "text": "calm down" }
  ],
  "author_keys": {
    "1": ["k_0b0f1c2d3e4f5a6b7c8d9e0f1a2b3c4d"],
    "2": ["k_a1b2c3d4e5f60718293a4b5c6d7e8f90", "k_f0e1d2c3b4a5968778695a4b3c2d1e0f"],
    "3": ["k_11112222333344445555666677778888"]
  }
}
```
- `id`: a UUID of version 4, written in lower case. The **commander** makes it; it is the id of the check for ever.
  The same id with exactly the same content again is the same check (the commander repeats a request that got no answer, byte for
  byte): answer it with the stored result. The same id with other content is `409`. An id the service has deleted is `410`.
- `source`: a random name the commander makes up for each of its servers (1 to 64 of `A-Z a-z 0-9 . _ -`). It is not the
  server's name; it only tells apart where messages came from.
- `channel`: `all` or `team`.
- `messages`: the marked message (`"target": true`, exactly one) and at most 3 before and 2 after it, in the order they were
  written. `seconds` is the distance to the marked message (negative before, 0 for the marked one, positive after; the
  marked one must have 0 and none may be further than an hour). `text` is at most 4000 characters; the marked one is not empty.
  `author` is a number as text, **meaningful in this request only**: the same number is the same person in this request, never in
  another. There is no name, no clock time and no language in a request (`language` is an optional field the commander does
  not use).
- `author_keys`: for every author number used, one or two keys, and no entry for a number that is not used. A key is `k_`
  and 32 to 64 digits `0-9a-f`. It is a pseudonym of one person that stays the same for ever (see below); the service uses it
  to find a person's messages again, and for nothing else. The second key of an author is the key of the Steam id of the same
  person.
- **Unknown fields are refused** (`422`), as are missing ones and wrong types: the commander sends exactly these.

Answer `201` (new) or `200` (the same check again), with a JSON body:
```json
{
  "id": "5d3c0e2a-6a53-4a0e-9f4b-0c7d2b9a8e11",
  "expires_at": "2027-01-22T21:40:02Z",
  "review": "flagged",
  "language": { "code": "en" },
  "abuse": { "score": 0.93, "threshold": 0.5, "flagged": true },
  "spam":  { "score": 0.02, "threshold": 0.5, "flagged": false },
  "model": "name-of-the-model"
}
```
- `id`: the id sent. `abuse` is required; `spam` may be `null` (a small model that does not rate spam). `score` and `threshold`
  are numbers, `flagged` says whether the score reached the threshold.
- `review`: why a person should look at it: `"flagged"` (the service asks for a decision), `"borderline"`, `"sample"` (a random
  sample to measure the model), or `null`. **Only `"flagged"` puts a message into the list "To decide" in the commander**;
  the others show up under "More" and need nothing.
- `expires_at`: when the service lets go of the message by itself (RFC 3339), or `null` while it waits for a decision (flagged)
  or keeps it for good. The commander deletes its own copy at the same time.
- `language.code`, `model`: shown to the person after they decided, never before. Other fields are ignored.

### `PUT /v1/checks/{id}/review`: a person decided

Body `{"verdict": "abuse" | "spam" | "neither" | "unsure"}`, answer `204`. It may be repeated with another verdict (the last one
counts). `404` with the error code `not_found` means: no such check (it has expired or was deleted). The commander sends a verdict
only after the check was answered, so the service always has the check when it arrives, unless it was deleted meanwhile.

### `DELETE /v1/checks/{id}`: forget one message

Answer `204`. It is also `204` when the service no longer has it. After a deletion the id is refused for ever (`410` for a check
with that id).

### `POST /v1/authors/delete`: forget a person

Body `{"keys": ["k_...", ...]}`, 1 to 64 keys, same form as above. The service deletes **every** check in which one of these keys
stands as an author, wherever in a request (also as context of somebody else's message) and **whatever its state**, including
what it keeps for training. Answer `200` `{"deleted": <number of checks removed>}` (0 is a valid answer: nothing was there).

### Errors

Every error is a JSON body with a `code` (lower-case letters and `_`, up to 32) and optionally a text, which the commander never shows
and never logs. How the commander reads the status of an answer:

| Status | Meaning for the commander |
|---|---|
| `2xx` with the body described above | It worked |
| `3xx` | Wrong address. Sending stops and the settings page says so (`wrong_address`) |
| `401` | The key is refused. Sending stops (`unauthorized`) |
| `404` | Wrong address: stops everything. The one exception: `404` with the code `not_found` on a verdict means that check is gone |
| `429`, `503` | The service is busy. Everything waits for `Retry-After` (seconds or a date; between a second and an hour, 30 seconds if missing) |
| `400`, `409`, `410`, `413`, `415`, `422` | The service will not take this item, ever. A check is dropped, a verdict is marked gone, and **a deletion that is refused is kept and shown** to the administrator, never dropped |
| anything else (`5xx`, no answer, timeout) | Try again later, with longer waits each time (5 seconds up to 5 minutes). A check that has not worked ten minutes after its first try is given up (`failed`) |
| a `2xx` that is not the answer described (a proxy's page) | Wrong address |

While sending is stopped (`unauthorized`, `wrong_address`) the commander asks `GET /v1/status` every five minutes and after each
save of the settings, and goes on by itself when it works. **If the name in `client` is not the one the commander saw at the first
success, it stops** (`other_client`: checks belong to the key's name) until an administrator saves the settings again to confirm it.

The order of work is: deletions, then verdicts, then checks, one request at a time.

## What leaves the program, and what never does

For every chat message of a player (`Say` and `TeamSay`, only those that passed the flood limit; never the server's own
messages) the commander sends one check: the message and the messages around it. What is in it:

| Sent | How |
|---|---|
| The text of the message and of the up to five around it | After the program cut out IP addresses, hardware ids, UUIDs and SteamIDs (the same cutting the moderation log uses), and replaced **names** |
| Who wrote what | Only a number per request (`1`, `2`, ...) and one or two **author keys** per number |
| Where | A random name per server (`source`) and the channel (`all` or `team`) |
| How far apart | The distance in seconds to the marked message |

**What never leaves:** a player's name, IP address, hardware id, UUID or SteamID (in clear), the real name or address of a
server, the clock time of a message, a user name of the commander, and the key of the service to any address other than the saved
one. A message of a player **without** a UUID, hardware id or SteamID is not taken in at all, nor used as context (such a
person could never be found and deleted again). A message whose writer cannot be told for sure from the game's player number (the
panel has not yet read who sits behind it, or the number was just given to somebody else) is not taken in either.

**Names.** In every text the names of the players who were on the server at that message, and of everybody who wrote one of the
messages of the request, are replaced by `@<n>`: the author number if the person is in the request, else the next free number.
Whole words only, upper and lower case alike, the longest name first, in one pass (what was put in is never replaced again);
a name of fewer than three characters only where it is written exactly like that. Names are data and never a pattern. This is
a safety net and not a promise: what a person writes about somebody in other words, or a nickname nobody has, stays in the text.

**Author keys** are made from the UUID (the hardware id when there is none) and the SteamID with a secret that stays in the data
folder (`identifier-key`), with their own purpose, so they differ from the keys the commander shows to people without the right
to see identifiers, and nobody can compute one from a UUID without the secret. They are **lasting**: the same person has the same
keys for ever. Deleting them at the service is how a person is removed ([below](#removing-a-person)). **If you lose the secret
file, the commander can no longer find the people it sent**; it says so where it is relevant.

## The conversation rule

Messages are grouped per server and channel (`all`, or one team). From the marked message outwards a message belongs to its
conversation while it is at most **five minutes** from its neighbour; at most 3 before and 2 after. A check is sent when two
later messages have arrived, or five minutes after the newest message of the conversation, so a check is some minutes behind
the chat. A restart sends what has been collected so far. At most 2000 messages wait to be sent; beyond that, and when the
internal queue (1024) is full, new messages are dropped and counted (the settings page shows the number) so that the game and the
panel never wait for the service.

## How long what is kept

The commander keeps its own copy of every message that was taken in (the table `chat_checks`, with the messages shown to
people) as follows. The retention of identifiers in the privacy settings, when set, is a limit for all of it.

| State | Kept |
|---|---|
| Waiting or ready, but not sent (the service is down or off) | At most 24 hours, then dropped |
| Failed (the service never answered) | 30 days from the message |
| Answered, not flagged, no decision | Until `expires_at` of the service |
| Answered, **flagged**, no decision | **Until somebody decides**, whatever the retention says: it is the one case where a text has no end by time. "Discard all undecided" ends it |
| Decided, not flagged | Until `expires_at`, at least a day after the decision |
| Decided, flagged | 30 days after it was scored, at least a day after the decision |
| A verdict that could not be sent (the service is down) | Holds its row for at most a day |

A check that goes while the service may hold it, and nobody decided on it, is deleted at the service too. When a **server is
removed** from the commander, all its checks go with it, and the undecided ones are deleted at the service. The deletions that
are on their way are kept in `chat_deletions` until the service confirmed them, then 30 days (so that you can
[send them again](#restoring-a-backup)).

The **service** keeps what nobody looked at for the time it states in `expires_at` (30 days is typical). What a person **decided on**
is kept by the service for training, **without a time limit, together with the lasting pseudonym of its writer**. This is the
reason a removal has to reach the service. What a model has already learned from a message cannot be taken back by a deletion.

## Switching off

Switching off in the settings stops taking messages in and drops every message that was not sent yet (its deletion is queued if
the service may already hold it). What was already sent and answered stays as above; messages flagged and not yet decided stay
on the page "Chat moderation" so that somebody can still decide, and **the verdict still goes out** as long as the address and the key
are there. The address or the key can be removed only while no deletion is outstanding (`deletions_pending`): they have to reach the
service first, or the person would stay stored there. Changing to another service (another origin) is refused for the same
reason, and needs the new key in the same request and a fresh login: **a saved key is never sent to another host**.

"Discard all undecided" removes every message nobody decided on, flagged ones too, and queues their deletion at the service.

## Backups and restoring

**The database gets schema version 13** with this feature (four tables: `chat_checks`, `chat_check_authors`, `chat_sources`,
`chat_deletions`). A program that does not know version 13 refuses to open it ([database.md](database.md)). **The way back to an
older version of the commander needs the backup (or the `panel.db` copy) from before the update**; anything done after the
update is not in it.

When you restore a **backup of the commander**:
- Everything the commander stored after the backup is gone: messages, decisions, and also **removals of people**. A person you
  removed after the backup is back in the database. **Remove them again** (the service may already have deleted them; the
  repeated deletion then simply finds nothing).
- Restore `identifier-key` and `provider-secret-key` from the same time. Without the first, the author keys change and the
  people sent earlier can no longer be found at the service; without the second, the saved key of the service does not open
  and the page says so (`key_unreadable`): enter the key again.

When the **service** is restored from a backup, deletions that were made after it are brought back there. In the settings,
**Resend deletions made since** a time (the time of the backup) sends the deletions that went through since then again.

## Removing a person

A Super admin removes a person with a preview and a confirmation ([player-data.md](player-data.md), *Removing one person*). The
chat part: the commander holds sending and intake, drops the person from the conversations in memory, queues the deletion of their
author keys (and of the keys that stood next to them for the same author, and of every check that was on its way) in the same
transaction in which the local rows go, and repeats it until the service confirms with `{"deleted": n}`. A deletion the service
refuses is shown on the settings page. Nothing is queued when no service was ever set up.

## Your duties

- **Only a service you host yourself is meant.** The messages of your players, with pseudonyms that identify them for ever, go to
  that service. Do not point the commander at somebody else's.
- **Tell your players.** They have to be told that chat is read by an automatic service and may be looked at by moderators, what
  is kept, for how long, and how to ask for removal. The text of your rules or a notice on the servers is yours to write.
- **You are responsible for the legal basis** (in the EU: the controller under the GDPR). The program gives you the tools, a
  retention, a way to remove a person and this documentation; it is not legal advice and does not decide for you whether this use
  is permitted where you are.
- Look at what the service **does with what it keeps** (training of a model): "forget the person" is a request that you have to
  be able to keep.
- Protect the service, its key and its data like the commander's own database.

## Trying it

Switch it on against a service on your own computer first (`http://127.0.0.1:<port>` is allowed), use the **Test** button
(it answers with a code: `unauthorized`, `wrong_address`, `no_connection`, `timeout`, `context_not_ready`, ...), look at the state
on the page, and write a few messages of your own in a test server. Nothing of it is sent while the switch is off.
