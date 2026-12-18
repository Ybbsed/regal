package main

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

// ---------------- KOReader Progress Sync (KOSync) ----------------

func checkKOSyncAuth(r *http.Request) bool {
	mu.RLock()
	u := state.Config.SyncUser
	stored := state.Config.SyncPassHash
	mu.RUnlock()
	hu := r.Header.Get("X-Auth-User")
	rawKey := strings.TrimSpace(r.Header.Get("X-Auth-Key"))

	userOK := subtle.ConstantTimeCompare([]byte(hu), []byte(u))
	if stored == "" {
		return userOK == 1
	}
	// KOReader sendet md5(Passwort); als Fallback wird auch Klartext akzeptiert.
	// Beide Vergleiche laufen immer, konstantzeitig und gegen den gespeicherten Hash.
	asMD5 := subtle.ConstantTimeCompare([]byte(syncKeyHash(strings.ToLower(rawKey))), []byte(stored))
	asPlain := subtle.ConstantTimeCompare([]byte(syncKeyHash(md5Hex([]byte(rawKey)))), []byte(stored))
	return userOK&(asMD5|asPlain) == 1
}

func handleKOSyncCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]string{"username": req.Username})
}

func handleKOSyncAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !checkKOSyncAuth(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Unauthorized"})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"authorized": "OK"})
}

func handleKOSyncPut(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !checkKOSyncAuth(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Unauthorized"})
		return
	}
	var entry KOSyncEntry
	if err := json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&entry); err != nil || entry.Document == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	doc := strings.ToLower(strings.TrimSpace(entry.Document))
	entry.Document = doc
	if entry.Percentage < 0 {
		entry.Percentage = 0
	} else if entry.Percentage > 1 {
		entry.Percentage = 1
	}
	entry.Timestamp = time.Now().Unix()

	mu.Lock()
	state.KOSync[doc] = entry
	for _, b := range booksList {
		if !b.Audio && (b.PartialMD5 == doc || b.FilenameMD5 == doc) {
			src := "KOReader"
			if entry.Device != "" {
				src = "KOReader · " + entry.Device
			}
			state.Pos[b.ID] = Pos{
				P:        entry.Percentage,
				At:       entry.Timestamp * 1000,
				Finished: entry.Percentage >= 0.985,
				Source:   src,
			}
		}
	}
	saveStateLocked()
	mu.Unlock()

	_ = json.NewEncoder(w).Encode(map[string]any{
		"document":  entry.Document,
		"timestamp": entry.Timestamp,
	})
}

func handleKOSyncGet(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if !checkKOSyncAuth(r) {
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "Unauthorized"})
		return
	}
	doc := strings.ToLower(strings.TrimSpace(r.PathValue("doc")))
	mu.RLock()
	entry, ok := state.KOSync[doc]
	mu.RUnlock()
	if !ok {
		w.Write([]byte("{}"))
		return
	}
	_ = json.NewEncoder(w).Encode(entry)
}
