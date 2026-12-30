package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// The Board view reads the work list that agents keep with the `board` command.
// Boxdeck never writes to that file. docs/board.md describes the tables it needs.
type boardCard struct {
	ID       int64    `json:"id"`
	Area     string   `json:"area"`
	Title    string   `json:"title"`
	State    string   `json:"state"`
	Worker   string   `json:"worker"`
	Since    int64    `json:"since"`
	Note     string   `json:"note,omitempty"`
	Features []string `json:"features,omitempty"`
	Commit   string   `json:"commit,omitempty"`
	Merge    string   `json:"merge,omitempty"`
	Proof    string   `json:"proof,omitempty"`
	SentBack string   `json:"sentBack,omitempty"`
	WaitsFor []string `json:"waitsFor,omitempty"` // "19" is a card, "q3" a question
}
type boardWorker struct {
	ID    string   `json:"id"`
	Areas []string `json:"areas"`
}
type boardQuestion struct {
	ID    int64  `json:"id"`
	From  string `json:"from"`
	Text  string `json:"text"`
	Asked int64  `json:"asked"`
}
type boardEvent struct {
	Card int64  `json:"card,omitempty"`
	At   int64  `json:"at"`
	Who  string `json:"who"`
	What string `json:"what"`
	Text string `json:"text,omitempty"`
}
type boardSnapshot struct {
	Enabled     bool            `json:"enabled"`
	Cards       []boardCard     `json:"cards"`
	Workers     []boardWorker   `json:"workers"`
	Questions   []boardQuestion `json:"questions"`
	Merged      int             `json:"merged"`
	MergedToday int             `json:"mergedToday"`
	Reviewer    string          `json:"reviewer,omitempty"`
}

func newBoard(enabled bool) boardSnapshot {
	return boardSnapshot{Enabled: enabled, Cards: []boardCard{}, Workers: []boardWorker{}, Questions: []boardQuestion{}}
}

// boardMergedLimit bounds the only list that grows without end.
const boardMergedLimit = 30

func (a *app) boardAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		jsonReply(w, http.StatusMethodNotAllowed, object{"error": "The board is read only here"})
		return
	}
	history := r.URL.Path == "/api/board/history"
	if a.cfg.Board == "" && !history {
		jsonReply(w, http.StatusOK, newBoard(false))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var answer any
	err := boardRead(ctx, a.cfg.Board, func(tx *sql.Tx) (err error) {
		if history {
			answer, err = boardHistory(ctx, tx, r.URL.Query().Get("id"))
			return err
		}
		answer, err = boardLoad(ctx, tx, time.Now())
		return err
	})
	switch {
	case errors.Is(err, errBoardCard):
		jsonReply(w, http.StatusNotFound, object{"error": "This card is not on the board"})
	case err != nil:
		jsonReply(w, http.StatusServiceUnavailable, object{"error": "The board file cannot be read"})
	default:
		// The page asks every few seconds and the board changes every few minutes.
		body, _ := json.Marshal(answer)
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
		w.Header().Set("ETag", tag)
		w.Header().Set("Cache-Control", "private, no-cache")
		if r.Header.Get("If-None-Match") == tag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(body)
	}
}

var errBoardCard = errors.New("no such card")

// boardRead opens the file for one request, so a restored copy is picked up, and gives
// visit one snapshot: a card cannot move between two of its queries.
func boardRead(ctx context.Context, path string, visit func(*sql.Tx) error) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	db, err := openMind(path)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return visit(tx)
}

func boardRows(ctx context.Context, tx *sql.Tx, visit func(*sql.Rows) error, query string, args ...any) error {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func boardLoad(ctx context.Context, tx *sql.Tx, now time.Time) (boardSnapshot, error) {
	out := newBoard(true)
	owner := map[string]string{} // area to its first worker, for a card nobody holds yet
	place := map[string]int{}
	err := boardRows(ctx, tx, func(rows *sql.Rows) error {
		var area, worker string
		if err := rows.Scan(&area, &worker); err != nil {
			return err
		}
		if owner[area] == "" {
			owner[area] = worker
		}
		if _, ok := place[worker]; !ok {
			place[worker] = len(out.Workers)
			out.Workers = append(out.Workers, boardWorker{ID: worker})
		}
		out.Workers[place[worker]].Areas = append(out.Workers[place[worker]].Areas, area)
		return nil
	}, `SELECT area,worker FROM areas ORDER BY CAST(worker AS INTEGER),worker,area`)
	if err != nil {
		return out, err
	}
	waits := map[int64][]string{}
	err = boardRows(ctx, tx, func(rows *sql.Rows) error {
		var card, ref int64
		var kind string
		if err := rows.Scan(&card, &kind, &ref); err != nil {
			return err
		}
		name := strconv.FormatInt(ref, 10)
		if kind == "question" {
			name = "q" + name
		}
		waits[card] = append(waits[card], name)
		return nil
	}, `SELECT card,kind,ref FROM blocks ORDER BY card,kind,ref`)
	if err != nil {
		return out, err
	}
	// The order is the one in which `board next` hands cards out.
	err = boardRows(ctx, tx, func(rows *sql.Rows) error {
		var c boardCard
		var features string
		if err := rows.Scan(&c.ID, &c.Area, &c.Title, &c.State, &c.Worker, &c.Since, &c.Note, &features, &c.Commit, &c.Merge, &c.Proof, &c.SentBack); err != nil {
			return err
		}
		if c.Worker == "" {
			c.Worker = owner[c.Area]
		}
		if !strings.HasPrefix(c.Proof, "https://") && !strings.HasPrefix(c.Proof, "http://") {
			c.Proof = ""
		}
		c.Since *= 1000
		c.Features = strings.Fields(features)
		c.WaitsFor = waits[c.ID]
		out.Cards = append(out.Cards, c)
		return nil
	}, `SELECT id,area,title,state,coalesce(owner,''),since,note,features,coalesce(sha,''),coalesce(merge_sha,''),coalesce(proof,''),
		CASE WHEN state IN ('todo','working') THEN coalesce((SELECT CASE what WHEN 'fail' THEN text END FROM history
			WHERE card=c.id AND what IN ('done','fail') ORDER BY id DESC LIMIT 1),'') ELSE '' END
		FROM cards c WHERE state NOT IN ('dropped','merged')
			OR id IN (SELECT id FROM cards WHERE state='merged' ORDER BY since DESC,id DESC LIMIT ?)
		ORDER BY CASE WHEN state='merged' THEN -since ELSE 0 END,top DESC,CASE WHEN state='todo' THEN prio ELSE since END,id`, boardMergedLimit)
	if err != nil {
		return out, err
	}
	err = boardRows(ctx, tx, func(rows *sql.Rows) error {
		var q boardQuestion
		if err := rows.Scan(&q.ID, &q.From, &q.Text, &q.Asked); err != nil {
			return err
		}
		q.Asked *= 1000
		out.Questions = append(out.Questions, q)
		return nil
	}, `SELECT id,asker,text,asked FROM questions WHERE answer IS NULL
		AND ask_to NOT GLOB '[0-9]*' AND ask_to<>'orchestrator' ORDER BY id`)
	if err != nil {
		return out, err
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).Unix()
	err = tx.QueryRowContext(ctx, `SELECT count(*),coalesce(sum(since>=?),0),
		coalesce((SELECT who FROM history WHERE what IN ('pass','fail') ORDER BY id DESC LIMIT 1),'')
		FROM cards WHERE state='merged'`, midnight).Scan(&out.Merged, &out.MergedToday, &out.Reviewer)
	return out, err
}

// boardHistory answers one card's story, or the latest moves of all cards when id is empty.
func boardHistory(ctx context.Context, tx *sql.Tx, id string) (object, error) {
	where, args := "what IN ('take','done','pass','fail','merged','free','block','unblock')", []any{}
	if id != "" {
		card, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return nil, errBoardCard
		}
		where, args = "card=?", append(args, card)
	}
	events := []boardEvent{}
	err := boardRows(ctx, tx, func(rows *sql.Rows) error {
		var e boardEvent
		if err := rows.Scan(&e.Card, &e.At, &e.Who, &e.What, &e.Text); err != nil {
			return err
		}
		e.At *= 1000
		events = append(events, e)
		return nil
	}, "SELECT card,at,who,what,text FROM history WHERE "+where+" ORDER BY id DESC LIMIT 40", args...)
	if err == nil && id != "" && len(events) == 0 {
		err = errBoardCard
	}
	return object{"events": events}, err
}
