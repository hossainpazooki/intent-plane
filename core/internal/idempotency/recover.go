package idempotency

// How a start reads the two files that hold used keys (CONTRACT.md §7.2). It
// reads them widely: a key too many refuses, a key too few approves.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/hossainpazooki/intent-plane/core/internal/intent"
)

// usedKeys is what a start finds in idempotency.jsonl and in the feed.
type usedKeys struct {
	onWholeLine map[intent.IdempotencyKey]string
	others      []string // keys that the feed, a piece or a damaged line shows, also twice
	missing     bool     // there is no idempotency.jsonl
	needsNL     bool     // it does not end in a line end
	feedIsBlank bool     // or missing

	// Numbers of lines in idempotency.jsonl.
	pieces, damaged []string
	lastPieceShows  bool // its key
}

// readUsedKeys reads both files, and makes and changes none.
func readUsedKeys(list, feed string) (u usedKeys, err error) {
	u.onWholeLine, u.feedIsBlank = make(map[intent.IdempotencyKey]string), true
	n := 0
	there, err := eachLine(list, func(line []byte) {
		n++
		u.needsNL = line[len(line)-1] != '\n'
		marked := n == 1 && bytes.HasPrefix(line, []byte("\ufeff")) // some editors write it at the start of a file
		if marked {
			line = line[len("\ufeff"):]
		}
		keys := textsUnder("key", line)
		switch line = trimSpace(line); {
		case len(line) == 0:
			return
		case line[0] == '{' && len(keys) > 0 && json.Valid(line) && utf8.Valid(line):
			if marked {
				break // an older gate reads no key here, so they are written back
			}
			for _, key := range keys {
				u.onWholeLine[intent.IdempotencyKey(key)] = ""
			}
			return
		case brokeOff(line):
			u.pieces, u.lastPieceShows = append(u.pieces, strconv.Itoa(n)), len(keys) > 0
		default:
			u.damaged = append(u.damaged, strconv.Itoa(n))
		}
		u.others = append(u.others, keys...)
	})
	if err != nil {
		return u, err
	}
	u.missing = !there
	_, err = eachLine(feed, func(line []byte) {
		u.feedIsBlank = u.feedIsBlank && len(trimSpace(line)) == 0
		types := textsUnder("type", line)
		if slices.Contains(types, "IDEMPOTENCY_RESERVED") {
			u.others = append(u.others, textsUnder("detail", line)...)
		}
		if slices.Contains(types, "ACHIEVED") {
			u.others = append(u.others, textsUnder("idempotency_key", line)...)
		}
	})
	return u, err
}

// eachLine gives each line of a file to read, with its line end. A file that is
// not there has none; one that cannot be read is an error.
func eachLine(path string, read func(line []byte)) (there bool, err error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	defer f.Close()
	br := bufio.NewReader(f) // not a bufio.Scanner: a line can have any length
	for {
		line, err := br.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return true, err
		}
		if len(line) > 0 {
			read(line)
		}
		if err == io.EOF {
			return true, nil
		}
	}
}

// trimSpace takes off what JSON counts as white space, and no more.
func trimSpace(line []byte) []byte { return bytes.Trim(line, " \t\r\n") }

// textsUnder gives each text on a line that is not empty and stands under this
// name in any letters (§9.1), as far as the line can be read, and goes on where
// an object follows an object. json.Unmarshal would give one of two such texts,
// and none of a line that broke off.
func textsUnder(name string, line []byte) (texts []string) {
	dec := json.NewDecoder(bytes.NewReader(line))
	for {
		token, err := dec.Token()
		if err != nil {
			return texts
		}
		for token == json.Delim('{') && dec.More() {
			member, err := dec.Token()
			if err != nil {
				return texts
			}
			var value json.RawMessage
			if dec.Decode(&value) != nil {
				return texts
			}
			var text string
			if strings.EqualFold(member.(string), name) && json.Unmarshal(value, &text) == nil && text != "" {
				texts = append(texts, text)
			}
		}
	}
}

// begunAsWritten says whether a line has the form of Reserve and asLine as far as
// it goes, {"key":"...","id":"..."}. It does not look at the two texts: versions of
// Go write some characters differently.
func begunAsWritten(line []byte) bool {
	for _, part := range []string{`{"key":"`, `","id":"`, `"}`} {
		n := min(len(line), len(part))
		if string(line[:n]) != part[:n] {
			return false
		}
		for ; n < len(line) && line[n] != '"'; n++ { // to the end of the text
			if line[n] == '\\' {
				n++
			}
		}
		line = line[min(n, len(line)):]
	}
	return true
}

// brokeOff says whether nothing is wrong with a line of the gate but that it ends
// too early, also within an escape, where json.Unmarshal names another fault, or
// within a character. In another form no write of the gate left it: then it is
// damaged, and a key can stand on it that nobody reads.
func brokeOff(line []byte) bool {
	var value json.RawMessage
	if !begunAsWritten(line) || json.NewDecoder(bytes.NewReader(line)).Decode(&value) != io.ErrUnexpectedEOF {
		return false
	}
	for n := range min(utf8.UTFMax, len(line)) {
		if cut := len(line) - n; utf8.Valid(line[:cut]) && !utf8.FullRune(line[cut:]) {
			return true
		}
	}
	return false
}

// notice says what a start made good or could not read, and names no key.
func (u usedKeys) notice(writtenBack int) string {
	var said []string
	if writtenBack > 0 {
		said = append(said, fmt.Sprintf("%d used key(s) written back into idempotency.jsonl", writtenBack))
	}
	if len(u.pieces) > 0 {
		shows := "shows its key"
		if !u.lastPieceShows {
			shows = "does not show its key"
		}
		said = append(said, fmt.Sprintf("%d line(s) of idempotency.jsonl broke off; the first: %s; the last of them %s. A write that broke off leaves such a line, and so does a line written by hand that is not finished, or a copy, which then lacks every key behind it",
			len(u.pieces), strings.Join(u.pieces[:min(5, len(u.pieces))], ", "), shows))
	}
	return strings.Join(said, "; ")
}

// stopError says why the gate does not start, and what its owner has to do.
func stopError(list string, damaged []string) error {
	return fmt.Errorf(`%s, line(s) %s: damaged, or a note that the file was missing. A used key may be lost, so the gate does not start. First, if this file or the feed was copied or restored, get a whole copy; its lines are other ones than those named here, so after the next step start the gate and go by what it says. Then compare the approvals with what was done, and write a line {"key":"...","id":""} in plain UTF-8 for each key that is missing, beginning on a new line. Look at the line(s) named here, and write one also for each key that you can read there, unless it also stands on a whole line that is not named. Last, take out the line(s) named here, all at once or from the last to the first, since the numbers move, and start the gate again`,
		list, strings.Join(damaged, ", "))
}
