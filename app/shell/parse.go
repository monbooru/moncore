package shell

import (
	"net/http"
	"strconv"
	"strings"
)

func ParseFormOK(w http.ResponseWriter, r *http.Request) bool {
	if err := r.ParseForm(); err != nil {
		ExternalErr(w, r, "Bad form data: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func RequiredFormFlash(w http.ResponseWriter, r *http.Request, field, msg string) (string, bool) {
	v := strings.TrimSpace(r.FormValue(field))
	if v == "" {
		FlashStatus(w, http.StatusBadRequest, msg)
		return "", false
	}
	return v, true
}

func RequiredFormExternal(w http.ResponseWriter, r *http.Request, field, msg string) (string, bool) {
	v := strings.TrimSpace(r.FormValue(field))
	if v == "" {
		ExternalErr(w, r, msg, http.StatusBadRequest)
		return "", false
	}
	return v, true
}

func PathInt64(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	raw := r.PathValue(name)
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		http.NotFound(w, r)
		return 0, false
	}
	return v, true
}

func FormInt64(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	// Status 200 so HTMX swaps the flash into the dialog (it drops 4xx swaps).
	writeFieldFlash := func(verb string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		WriteInlineFlash(w, "err", verb+" "+name+".")
	}
	raw := strings.TrimSpace(r.FormValue(name))
	if raw == "" {
		writeFieldFlash("Missing")
		return 0, false
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		writeFieldFlash("Invalid")
		return 0, false
	}
	return v, true
}

// The id goes first, so a request wrong about both answers 404.
func IDAndForm(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, ok := PathInt64(w, r, "id")
	if !ok {
		return 0, false
	}
	if !ParseFormOK(w, r) {
		return 0, false
	}
	return id, true
}
