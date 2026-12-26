package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"

	"github.com/jackc/pgx/v5"
)

type mediaNodeRange struct {
	Name  string `json:"name"`
	IP    string `json:"ip"`
	Role  string `json:"role"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}
type inventory struct {
	Revision int64            `json:"revision"`
	Entries  []mediaNodeRange `json:"entries"`
}

func (v *inventory) validate() bool {
	if v.Revision < 1 || v.Entries == nil || len(v.Entries) > 128 {
		return false
	}
	for i := range v.Entries {
		n := &v.Entries[i]
		n.Name = strings.TrimSpace(n.Name)
		ip, e := netip.ParseAddr(n.IP)
		if e != nil || ip.Zone() != "" || ip.Unmap().IsUnspecified() || ip.IsMulticast() || n.Name == "" || len(n.Name) > 120 || n.Start < 1 || n.End < n.Start || n.End > 65535 {
			return false
		}
		n.IP = ip.Unmap().String()
		switch n.Role {
		case "pbx", "relay", "proxy":
		default:
			return false
		}
		for _, prev := range v.Entries[:i] {
			if n.IP == prev.IP && n.Start <= prev.End && prev.Start <= n.End {
				return false
			}
		}
	}
	return true
}
func (s *Server) handleInventory(w http.ResponseWriter, r *http.Request) {
	if !s.mediaAccess(w, r) {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var v inventory
	var err error
	db := s.MediaPolicies.DB
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		dec.DisallowUnknownFields()
		if dec.Decode(&v) != nil || dec.Decode(new(any)) != io.EOF || !v.validate() {
			s.respondError(w, 400, "Check IP, role and non-overlapping RTP ranges (1–65535)")
			return
		}
		err = db.QueryRow(r.Context(), "UPDATE gateway_media_inventory SET entries=$1,revision=revision+CASE WHEN entries=$1 THEN 0 ELSE 1 END WHERE singleton AND revision=$2 RETURNING revision", v.Entries, v.Revision).Scan(&v.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			s.respondError(w, 409, "Inventory changed. Reload before saving.")
			return
		}
	} else {
		err = db.QueryRow(r.Context(), "SELECT revision,entries FROM gateway_media_inventory WHERE singleton").Scan(&v.Revision, &v.Entries)
	}
	if err != nil {
		s.respondError(w, 503, "Media inventory unavailable")
		return
	}
	if r.Method == http.MethodPut {
		s.activeRoutes.invalidate()
	}
	s.respondJSON(w, 200, v)
}
