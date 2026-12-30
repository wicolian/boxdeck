# Board

The Board shows a shared work list for agents: what is open, who has which card and for how long, what is in review, what is merged, and what waits for you. Boxdeck only reads the list. Another program writes it.

## Turn it on

Add the path of the board file to the deck config and restart boxdeck:

```json
"board": "~/work/board.db"
```

Without this setting the Board has no menu entry.

## On the page

- The first line says what is true now. A question for you comes before everything else, with the worker who asked and the cards that wait for the answer. Answer it where you talk to your agents.
- Each worker is a puffin with its number on the chest, and a row in the crew list. It paints while it has a card in hand, looks through a spyglass while it reviews, holds a watch while its work waits, and sleeps when it has nothing in hand. A puffin that is out leaves its shadow in the list.
- The page asks for changes every three seconds while it is open. The worker who moved a card flies to it, carries it to its new column and flies home. Several moves can be in the air at the same time. A merged card lets signal flags fly.
- When you come back, the Board first shows the moves you missed (10 at most). A page that just opened shows the last 6 when you missed none. **Skip** goes to now.
- **Replay** shows the last 24 moves again.
- With T3 Code connected, a card in hand says what its worker does this second, and the line under it runs. The Board finds the worker by the title of the thread: `Worker 7: ...` or `App 7: ...`. The line is not a measure of progress.
- A card that is in hand for more than two hours is named under the first line.
- The flags on the columns are real signal flags. P: ready to sail. D: keep clear, I am at work. Q: I ask for clearance. C: yes. K: I want to talk to you.
- The sun and moon button changes the Board between dark and light. The browser remembers it. The rest of the deck stays dark.
- With reduced motion set on the device, cards change place at once and the crew stands still.

## The file

An SQLite file with these tables. Times are Unix seconds. Extra columns are ignored.

| Table | Columns |
| --- | --- |
| `cards` | `id`, `area`, `title`, `prio`, `top`, `state`, `owner`, `sha`, `proof`, `merge_sha`, `note`, `features` (separated by spaces), `since` |
| `areas` | `area`, `worker` |
| `questions` | `id`, `card`, `asker`, `ask_to`, `text`, `asked`, `answer` |
| `blocks` | `card`, `kind` (`card` or `question`), `ref` |
| `history` | `id`, `card`, `at`, `who`, `what`, `text` |

`state` is `todo`, `working`, `review`, `approved`, `merged`, `waiting` or `dropped`. `what` is `add`, `take`, `done`, `pass`, `fail`, `merged`, `block`, `unblock`, `free`, `drop`, `ask` or `answer`. Workers have numbers. An open question whose `ask_to` is a name, other than `orchestrator`, is a question for you. Whoever passed or sent back a card last is the reviewer.

## API

Both need the owner's sign-in or a full agent token. A read-only token gets `403`.

- `GET /api/board` returns `enabled`, `cards`, `workers`, `questions`, `merged`, `mergedToday` and `reviewer`. Times are Unix milliseconds. `cards` holds every open card and the 30 merged last. `waitsFor` lists cards (`"19"`) and questions (`"q3"`). Send the `ETag` back as `If-None-Match` to get `304` when nothing changed. `503` means the file cannot be read.
- `GET /api/board/history?id=19` returns the last 40 events of a card as `events`, newest first. Without `id` it returns the last 40 moves of all cards.
