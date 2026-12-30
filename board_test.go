package main

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The board file belongs to other programs and names private work. Only the signed-in owner
// may read it, nothing may write it, and only a question for a person counts as "for you".
func TestBoardIsPrivateReadOnlyAndNamesWhatWaits(t *testing.T) {
	a := testApp(t)
	a.cfg.ReadOnlyTokens = []string{"bdr_screen"}
	a.cfg.Board = filepath.Join(t.TempDir(), "board.db")
	db, err := sql.Open("sqlite", a.cfg.Board)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`
		CREATE TABLE cards(id INTEGER PRIMARY KEY, area TEXT, title TEXT, prio INTEGER DEFAULT 5, top INTEGER DEFAULT 0, state TEXT,
			owner TEXT, sha TEXT, proof TEXT, merge_sha TEXT, note TEXT DEFAULT '', features TEXT DEFAULT '', since INTEGER);
		CREATE TABLE areas(area TEXT, worker TEXT);
		CREATE TABLE questions(id INTEGER PRIMARY KEY, card INTEGER, asker TEXT, ask_to TEXT, text TEXT, asked INTEGER, answer TEXT);
		CREATE TABLE blocks(card INTEGER, kind TEXT, ref INTEGER);
		CREATE TABLE history(id INTEGER PRIMARY KEY, card INTEGER, at INTEGER, who TEXT, what TEXT, text TEXT DEFAULT '');
		INSERT INTO areas VALUES('tides','3'),('berths','4');
		INSERT INTO cards(id,area,title,top,state,owner,proof,since) VALUES
			(1,'tides','Later card',0,'todo',NULL,NULL,100), (2,'berths','Sent back',1,'todo','4','javascript:alert(1)',200),
			(3,'tides','In hand',0,'working','3',NULL,300), (4,'berths','On hold',0,'waiting','4',NULL,400), (5,'tides','Gone',0,'dropped','3',NULL,500);
		INSERT INTO blocks VALUES(4,'question',1),(4,'card',3);
		INSERT INTO questions VALUES(1,4,'4','robin','Pay first?',350,NULL),(2,4,'4','3','For a worker',351,NULL),(3,4,'4','robin','Old one',352,'Yes');
		INSERT INTO history(card,at,who,what,text) VALUES(2,150,'4','take',''),(2,170,'4','done',''),(2,200,'7','fail','No price shown');`); err != nil {
		t.Fatal(err)
	}
	db.Close()
	before, _ := os.ReadFile(a.cfg.Board)

	for _, path := range []string{"/api/board", "/api/board/history?id=2"} {
		if w := request(a, "GET", path, false); w.Code != 401 {
			t.Fatalf("%s without sign-in: %d", path, w.Code)
		}
		if w := bearerRequest(a, "GET", path, "bdr_screen", ""); w.Code != 403 {
			t.Fatalf("%s with a read-only token: %d", path, w.Code)
		}
		if w := request(a, "POST", path, true); w.Code != 405 && w.Code != 403 {
			t.Fatalf("%s accepts a write: %d", path, w.Code)
		}
	}

	w := request(a, "GET", "/api/board", true)
	var got boardSnapshot
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 {
		t.Fatal(w.Code, err, w.Body)
	}
	cards := map[int64]boardCard{}
	order := []int64{}
	for _, c := range got.Cards {
		cards[c.ID] = c
		order = append(order, c.ID)
	}
	if len(order) != 4 || order[0] != 2 {
		t.Fatalf("a card sent back comes first and a dropped card is left out: %v", order)
	}
	if c := cards[2]; c.SentBack != "No price shown" || c.Proof != "" {
		t.Fatalf("sent back: %+v", c)
	}
	if c := cards[1]; c.Worker != "3" {
		t.Fatalf("a card nobody holds shows who the area belongs to: %+v", c)
	}
	if c := cards[4]; strings.Join(c.WaitsFor, " ") != "3 q1" || c.Since != 400000 {
		t.Fatalf("on hold: %+v", c)
	}
	if len(got.Questions) != 1 || got.Questions[0].Text != "Pay first?" {
		t.Fatalf("questions for a person: %+v", got.Questions)
	}

	again := httptest.NewRequest("GET", "/api/board", nil)
	again.SetBasicAuth(a.cfg.User, a.cfg.Password)
	again.Header.Set("If-None-Match", w.Header().Get("ETag"))
	same := httptest.NewRecorder()
	a.ServeHTTP(same, again)
	if same.Code != http.StatusNotModified || same.Body.Len() != 0 {
		t.Fatalf("an unchanged board is not sent twice: %d", same.Code)
	}
	if after, _ := os.ReadFile(a.cfg.Board); string(after) != string(before) {
		t.Fatal("reading changed the board file")
	}

	a.cfg.Board = filepath.Join(t.TempDir(), "missing.db")
	if w := request(a, "GET", "/api/board", true); w.Code != 503 {
		t.Fatalf("a missing file: %d", w.Code)
	}
	if _, err := os.Stat(a.cfg.Board); err == nil {
		t.Fatal("reading a missing board created it")
	}
}
