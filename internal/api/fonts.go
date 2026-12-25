package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"reader-tool/internal/store"
)

const maxFontBytes = 30 << 20

func (s *Server) handleListFonts(w http.ResponseWriter, r *http.Request) {
	fonts, err := s.store.ListCustomFonts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"fonts": fonts})
}

func (s *Server) handleUploadFont(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxFontBytes+1<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeError(w, http.StatusBadRequest, "invalid multipart upload (max 30MB)")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "missing font file field 'file'")
		return
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxFontBytes+1))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read uploaded font failed")
		return
	}
	if int64(len(data)) > maxFontBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "font file exceeds 30MB limit")
		return
	}

	format, ext, ok := detectFontMagic(data)
	if !ok {
		writeError(w, http.StatusBadRequest, "unsupported or invalid font file (expected woff2/woff/ttf/otf)")
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(header.Filename), filepath.Ext(header.Filename))
	}
	if name == "" {
		name = "自定义字体"
	}

	sum := sha256.Sum256(data)
	shortHash := hex.EncodeToString(sum[:6])
	filename := fmt.Sprintf("font-%s%s", shortHash, ext)
	family := "ReaderFont-" + shortHash

	dst := filepath.Join(s.fontsDir, filename)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		writeError(w, http.StatusInternalServerError, "save font file failed")
		return
	}

	rec, err := s.store.AddCustomFont(r.Context(), store.CustomFont{
		Name:     name,
		Family:   family,
		Filename: filename,
		Format:   format,
		FileSize: int64(len(data)),
	})
	if err != nil {
		// Likely duplicate font family already uploaded.
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "this font file is already uploaded")
			return
		}
		_ = os.Remove(dst)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, rec)
}

func (s *Server) handleServeFont(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid font id")
		return
	}
	f, err := s.store.GetCustomFont(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "font not found")
		return
	}
	// Protect against path traversal via filename.
	safePath := filepath.Join(s.fontsDir, filepath.Base(f.Filename))
	var ct string
	switch f.Format {
	case "woff2":
		ct = "font/woff2"
	case "woff":
		ct = "font/woff"
	case "otf":
		ct = "font/otf"
	default:
		ct = "font/ttf"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, safePath)
}

func (s *Server) handleDeleteFont(w http.ResponseWriter, r *http.Request) {
	id, err := parseID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid font id")
		return
	}
	f, err := s.store.DeleteCustomFont(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "font not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = os.Remove(filepath.Join(s.fontsDir, filepath.Base(f.Filename)))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func detectFontMagic(data []byte) (format string, ext string, ok bool) {
	if len(data) < 4 {
		return "", "", false
	}
	magic := data[:4]
	switch {
	case bytes.Equal(magic, []byte("wOF2")):
		return "woff2", ".woff2", true
	case bytes.Equal(magic, []byte("wOFF")):
		return "woff", ".woff", true
	case bytes.Equal(magic, []byte("OTTO")):
		return "otf", ".otf", true
	case bytes.Equal(magic, []byte{0x00, 0x01, 0x00, 0x00}), bytes.Equal(magic, []byte("true")):
		return "ttf", ".ttf", true
	default:
		return "", "", false
	}
}
