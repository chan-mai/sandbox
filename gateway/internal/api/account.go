package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/chan-mai/sandbox/gateway/internal/account"
	"github.com/chan-mai/sandbox/gateway/internal/apierr"
)

type principalKey struct{}

func principalOf(r *http.Request) account.Principal {
	p, _ := r.Context().Value(principalKey{}).(account.Principal)
	return p
}

func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.accounts.Authenticate(bearer(r))
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sandbox"`)
			writeJSON(w, http.StatusUnauthorized, errorBody("missing or invalid api key or session"))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !principalOf(r).Admin() {
			writeJSON(w, http.StatusForbidden, errorBody("admin role required"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

// 資格情報の発行はパスキーのセッション限定
func requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principalOf(r).Kind != account.KindSession {
			writeJSON(w, http.StatusForbidden, errorBody("this operation requires a passkey session, not an api key"))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSON(w, http.StatusBadRequest, errorBody("invalid request body: "+err.Error()))
		return false
	}
	return true
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, principalOf(r))
}

// 所有者名でのVM, スナップショット引き継ぎ防止
func (s *Server) checkNameFree(name string) error {
	if _, err := s.accounts.User(name); err == nil {
		return fmt.Errorf("user %q already exists: %w", name, apierr.ErrConflict)
	}
	if s.b != nil && s.b.HasOwner(name) {
		return fmt.Errorf("name %q still owns machines, snapshots, or egress policies of a deleted user, choose another name: %w", name, apierr.ErrConflict)
	}
	return nil
}

type renameRequest struct {
	Name string `json:"name"`
}

// 全ノードのVM, スナップショットの所有者変更, 失敗時は元の名前へ復元
func (s *Server) renameSelf(w http.ResponseWriter, r *http.Request) {
	var req renameRequest
	if !decodeBody(w, r, &req) {
		return
	}
	p := principalOf(r)
	if req.Name == p.User {
		writeJSON(w, http.StatusOK, p)
		return
	}
	if err := s.checkNameFree(req.Name); err != nil {
		s.writeError(w, err)
		return
	}
	if err := s.accounts.RenameUser(p.User, req.Name); err != nil {
		s.writeError(w, err)
		return
	}
	if err := s.b.RenameOwner(r.Context(), p.User, req.Name); err != nil {
		s.log.Error("rename owner failed", "from", p.User, "to", req.Name, "err", err)
		if rerr := s.accounts.RenameUser(req.Name, p.User); rerr != nil {
			s.log.Error("restore user name failed", "user", p.User, "err", rerr)
		}
		s.writeError(w, err)
		return
	}
	s.log.Info("user renamed", "from", p.User, "to", req.Name)
	p.User = req.Name
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if err := s.accounts.DeleteSession(principalOf(r).TokenID); err != nil {
		s.writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type createAPIKeyRequest struct {
	Name string `json:"name"`
	// 0, 省略で無期限
	ExpiresInDays int `json:"expires_in_days"`
}

type createAPIKeyResponse struct {
	account.APIKey
	Token string `json:"token"`
}

func (s *Server) listAPIKeys(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := principalOf(r).User
		if admin {
			user = r.URL.Query().Get("user")
		}
		writeJSON(w, http.StatusOK, s.accounts.ListAPIKeys(user))
	}
}

func (s *Server) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var req createAPIKeyRequest
	if !decodeBody(w, r, &req) {
		return
	}
	key, token, err := s.accounts.CreateAPIKey(principalOf(r).User, req.Name, time.Duration(req.ExpiresInDays)*24*time.Hour)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, createAPIKeyResponse{APIKey: key, Token: token})
}

func (s *Server) deleteAPIKey(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := principalOf(r).User
		if admin {
			user = ""
			s.logAdmin(r, "")
		}
		if err := s.accounts.DeleteAPIKey(user, r.PathValue("id")); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) listPasskeys(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := principalOf(r).User
		if admin {
			user = r.PathValue("name")
		}
		writeJSON(w, http.StatusOK, s.accounts.ListPasskeys(user))
	}
}

func (s *Server) deletePasskey(admin bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := principalOf(r).User
		if admin {
			user = r.PathValue("name")
			s.logAdmin(r, user)
		}
		// 本人の最後の1件削除はサインイン不能
		if err := s.accounts.DeletePasskey(user, r.PathValue("id"), !admin); err != nil {
			s.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.accounts.Users())
}

type enrollmentResponse struct {
	account.Enrollment
	URL string `json:"url"`
}

// トークンはURLフラグメント, サーバのログ非記録
func (s *Server) enrollmentURL(token string, e account.Enrollment) enrollmentResponse {
	return enrollmentResponse{Enrollment: e, URL: s.passkeys.origin + "/enroll#" + url.Values{"token": {token}}.Encode()}
}

func (s *Server) issueEnrollment(user string) (enrollmentResponse, error) {
	token, e, err := s.accounts.CreateEnrollment(user)
	if err != nil {
		return enrollmentResponse{}, err
	}
	return s.enrollmentURL(token, e), nil
}

func (s *Server) issueInvitation(role account.Role) (enrollmentResponse, error) {
	token, e, err := s.accounts.CreateInvitation(role)
	if err != nil {
		return enrollmentResponse{}, err
	}
	return s.enrollmentURL(token, e), nil
}

func (s *Server) createEnrollment(w http.ResponseWriter, r *http.Request) {
	s.logAdmin(r, r.PathValue("name"))
	res, err := s.issueEnrollment(r.PathValue("name"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

type invitationRequest struct {
	Role account.Role `json:"role"`
}

func (s *Server) createInvitation(w http.ResponseWriter, r *http.Request) {
	var req invitationRequest
	if !decodeBody(w, r, &req) {
		return
	}
	res, err := s.issueInvitation(req.Role)
	if err != nil {
		s.writeError(w, err)
		return
	}
	s.log.Info("invitation issued", "admin", principalOf(r).User, "role", res.Role)
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request) {
	u, err := s.accounts.User(r.PathValue("name"))
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

// 自身の変更, 削除は不可
func (s *Server) notSelf(w http.ResponseWriter, r *http.Request) bool {
	if r.PathValue("name") == principalOf(r).User {
		writeJSON(w, http.StatusConflict, errorBody("cannot change or delete your own account"))
		return false
	}
	return true
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	var req account.UserUpdate
	if !decodeBody(w, r, &req) || !s.notSelf(w, r) {
		return
	}
	s.logAdmin(r, r.PathValue("name"))
	u, err := s.accounts.UpdateUser(r.PathValue("name"), req)
	if err != nil {
		s.writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	if !s.notSelf(w, r) {
		return
	}
	name := r.PathValue("name")
	s.logAdmin(r, name)
	err := s.accounts.DeleteUser(name)
	// 前回の削除で残ったVM, スナップショットの再削除
	if errors.Is(err, apierr.ErrNotFound) && s.b != nil && s.b.HasOwner(name) {
		err = nil
	}
	if err != nil {
		s.writeError(w, err)
		return
	}
	if s.b != nil {
		if err := s.b.DeleteOwner(context.WithoutCancel(r.Context()), name); err != nil {
			s.log.Error("delete resources of user failed", "user", name, "err", err)
			s.writeError(w, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// 他ユーザのリソース操作の追跡用
func (s *Server) logAdmin(r *http.Request, owner string) {
	s.log.Info("admin operation", "admin", principalOf(r).User, "method", r.Method, "path", r.URL.Path, "owner", owner)
}

// ホストのrootのみ接続可能なUnixドメインソケット用
func (s *Server) AdminSocketHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /enrollments/{name}", func(w http.ResponseWriter, r *http.Request) {
		res, err := s.issueEnrollment(r.PathValue("name"))
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.log.Info("enrollment issued via admin socket", "user", res.User)
		writeJSON(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /invitations", func(w http.ResponseWriter, r *http.Request) {
		var req invitationRequest
		if !decodeBody(w, r, &req) {
			return
		}
		res, err := s.issueInvitation(req.Role)
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.log.Info("invitation issued via admin socket", "role", res.Role)
		writeJSON(w, http.StatusCreated, res)
	})
	mux.HandleFunc("POST /nodes", func(w http.ResponseWriter, r *http.Request) {
		var req addNodeRequest
		if !decodeBody(w, r, &req) {
			return
		}
		n, err := s.b.AddNode(req.Name)
		if err != nil {
			s.writeError(w, err)
			return
		}
		s.log.Info("node added via admin socket", "node", n.ID, "name", n.Name)
		writeJSON(w, http.StatusCreated, n)
	})
	return mux
}
