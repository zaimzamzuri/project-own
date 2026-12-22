package helper

// The app list (package applist) says which versions of other people's
// software this server installs. The panel has the newest signed one fetched
// with a check for updates, and before something is installed or updated.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/projectownhq/own/internal/applist"
)

// AppList says which list this server uses.
type AppList struct {
	Made time.Time `json:"made"`
	// From is "program" (the one Project OWN came with), "signed" (a newer
	// one) or "own" (with the server owner's own versions over it).
	From string `json:"from"`
	// Problems are mistakes in the owner's own list.
	Problems []string `json:"problems,omitempty"`
}

// appListURL is where the newest list is published; tests point it elsewhere.
var appListURL = applist.URL

// appListWait is the longest a server waits for the newest list: without it,
// it goes on with the one it has.
const appListWait = 20 * time.Second

func init() {
	register("applist.status", func(context.Context, json.RawMessage, *logBuf) (any, error) { return appListNow(), nil })
	register("applist.refresh", func(ctx context.Context, _ json.RawMessage, _ *logBuf) (any, error) {
		ctx, cancel := context.WithTimeout(ctx, appListWait)
		defer cancel()
		raw, err := download(ctx, appListURL, applist.MaxSize+1)
		if err != nil {
			return nil, fmt.Errorf("couldn't get the newest app list: %w", err)
		}
		if _, err := applist.Take(raw, time.Now()); err != nil && !errors.Is(err, applist.ErrNotNewer) {
			return nil, err
		}
		return appListNow(), nil
	})
}

func appListNow() AppList {
	l, from := applist.InUse()
	out := AppList{Made: l.Made, From: from}
	for _, err := range applist.OwnProblems() {
		out.Problems = append(out.Problems, err.Error())
	}
	return out
}
