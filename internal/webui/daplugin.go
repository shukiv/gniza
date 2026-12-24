package webui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	// daRefusalsAllowed is how many sessions DirectAdmin may refuse for
	// one account within daRefusalWindow before the account socket stops
	// asking and refuses on its own for the rest of the window. A person
	// whose session expired is refused once and signs in again; a
	// process guessing sessions is refused thousands of times, and every
	// one of those was a call from root to DirectAdmin's own API -- and,
	// if DirectAdmin's brute-force monitor counts them, a step toward the
	// server locking out its own address.
	daRefusalsAllowed = 5
	daRefusalWindow   = time.Minute
)

// refusalLog counts recent refusals per account.
type refusalLog struct {
	mu    sync.Mutex
	since map[string]refusalCount
	now   func() time.Time
}

type refusalCount struct {
	count int
	from  time.Time
}

// blocked says whether an account has been refused too often lately to
// be worth asking DirectAdmin about again yet.
func (l *refusalLog) blocked(account string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	entry, found := l.since[account]
	if !found || l.clock().Sub(entry.from) >= daRefusalWindow {
		return false
	}
	return entry.count >= daRefusalsAllowed
}

// refused records one refusal.
func (l *refusalLog) refused(account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.since == nil {
		l.since = map[string]refusalCount{}
	}
	now := l.clock()
	entry, found := l.since[account]
	if !found || now.Sub(entry.from) >= daRefusalWindow {
		entry = refusalCount{from: now}
	}
	entry.count++
	l.since[account] = entry
	// A map that only grows is a map a process could grow: one entry
	// per account name is the most it can hold, but the entries of
	// accounts long quiet are not kept for nothing.
	if len(l.since) > 1024 {
		for name, stale := range l.since {
			if now.Sub(stale.from) >= daRefusalWindow {
				delete(l.since, name)
			}
		}
	}
}

// accepted forgets an account's refusals: the session it carries is
// real, so what came before was not a guess that is still going on.
func (l *refusalLog) accepted(account string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.since, account)
}

func (l *refusalLog) clock() time.Time {
	if l.now != nil {
		return l.now()
	}
	return time.Now()
}

const (
	// daSessionHeader and daKeyHeader carry the session DirectAdmin put
	// in the plugin's environment.
	//
	// They are headers rather than cookies because nothing here is a
	// browser: the plugin script is handed SESSION_ID and SESSION_KEY by
	// DirectAdmin and sets them on a request of its own to this socket.
	// A browser never speaks to this socket and cannot put anything in
	// these -- but that is the plugin's promise to keep, not this end's,
	// so what arrives in them is treated as a claim and put to
	// DirectAdmin before it is worth anything.
	daSessionHeader = "X-Gniza-DA-Session"
	daKeyHeader     = "X-Gniza-DA-Key"
)

// daVerifier is DirectAdmin's answer to whose session this is.
// *daSessionVerifier is the one that asks a real panel; a test answers
// without one.
type daVerifier interface {
	verify(ctx context.Context, sessionID, sessionKey string) (daPrincipal, error)
}

// WithDirectAdmin checks plugin sessions against the panel at panelURL,
// which is DirectAdmin's own address on this server. Without it no
// DirectAdmin socket can be opened, which is the point: there would be
// nothing to check a session against.
func WithDirectAdmin(panelURL string) Option {
	return func(s *Server) { s.daSessions = newDASessionVerifier(panelURL) }
}

// daPrincipalKey carries who DirectAdmin said is asking.
type daPrincipalKey struct{}

// daPrincipalOf is who DirectAdmin said is behind a request: the
// administrator on the plugin socket, the account on the account socket.
// A zero value means the request did not come through either check,
// which no handler behind them can see.
func daPrincipalOf(r *http.Request) daPrincipal {
	who, _ := r.Context().Value(daPrincipalKey{}).(daPrincipal)
	return who
}

// requireDirectAdminAdmin refuses everything that is not an
// administrator's live DirectAdmin session.
//
// This is the whole of the authorization on that socket. The socket is
// owned by the service account named in plugin.conf's admin_run_as, so
// the uid on the other end says "DirectAdmin's plugin runner" and
// nothing about who reached the page -- it is one account acting for
// whoever DirectAdmin let through, possibly for several people at once.
// So the peer uid is not consulted at all, and the session is put to
// DirectAdmin on every request. See docs/adr/0020.
func (s *Server) requireDirectAdminAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.daSessions == nil {
			// A socket with no way to check a session would otherwise
			// serve every customer's backups to whoever opened it.
			http.Error(w, "this server cannot check DirectAdmin sessions",
				http.StatusServiceUnavailable)
			return
		}
		sessionID := r.Header.Get(daSessionHeader)
		sessionKey := r.Header.Get(daKeyHeader)
		if sessionID == "" || sessionKey == "" {
			http.Error(w, "this page is opened from DirectAdmin", http.StatusUnauthorized)
			return
		}

		who, err := s.daSessions.verify(r.Context(), sessionID, sessionKey)
		if err != nil {
			// The error can name the session it was asked about, so it
			// goes to the log and not to the page.
			s.log.Warn("directadmin plugin: session refused", "error", err)
			if errors.Is(err, errDASessionUnavailable) {
				http.Error(w, "DirectAdmin did not answer, so nothing can say who is asking",
					http.StatusServiceUnavailable)
				return
			}
			http.Error(w, "DirectAdmin did not accept this session; sign in again",
				http.StatusForbidden)
			return
		}
		// A reseller's session is a real DirectAdmin session and is
		// refused here rather than by the page, because the page is
		// account-wide: it reads every destination credential this
		// server holds and can restore over any account on it.
		if who.UserType != "admin" {
			s.log.Warn("directadmin plugin: not an administrator",
				"account", who.Username, "type", who.UserType)
			http.Error(w, "this page is for DirectAdmin administrators", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r.WithContext(
			context.WithValue(r.Context(), daPrincipalKey{}, who)))
	})
}

// requireDirectAdminAccount is the account socket's half of the same
// check: the request has to come from the account's own live DirectAdmin
// session, and not merely from a process running as the account.
//
// The peer uid already names the account (peer.go). What it cannot say
// is whether a person is at the keyboard: a cron job, a compromised site
// and the customer's browser all run as the same uid. On cPanel the
// plugin proves the session with a one-use capability (ADR 0013). On
// DirectAdmin the plugin is handed the session itself and replays it,
// and DirectAdmin's answer has to name the account the socket attributed
// the request to. Under login-as DirectAdmin answers as the customer
// being impersonated, which is the right answer here: what the page may
// do is the customer's, whoever is doing it. The account type is not
// consulted: an administrator's own account is still their own.
//
// It returns the request with the principal on it, so the page can say
// where DirectAdmin serves it from (liveURLFor, fontBaseFor), or nothing
// after having answered.
func (s *Server) requireDirectAdminAccount(w http.ResponseWriter, r *http.Request, account string) (*http.Request, bool) {
	sessionID := r.Header.Get(daSessionHeader)
	sessionKey := r.Header.Get(daKeyHeader)
	if sessionID == "" || sessionKey == "" {
		http.Error(w, "Open Gniza from inside DirectAdmin.", http.StatusForbidden)
		return nil, false
	}
	// Refused too often lately: not asked about again until the window
	// passes. The count is per account because the uid is what a
	// guessing process has, and the refusal costs DirectAdmin nothing.
	if s.daRefusals.blocked(account) {
		http.Error(w, "DirectAdmin has refused too many sessions for this account. "+
			"Wait a minute, then open Gniza from inside DirectAdmin.", http.StatusTooManyRequests)
		return nil, false
	}
	who, err := s.daSessions.verify(r.Context(), sessionID, sessionKey)
	if err != nil {
		// The error can name the session it was asked about, so it
		// goes to the log and not to the page.
		s.log.Warn("account interface: DirectAdmin session refused", "account", account, "error", err)
		if errors.Is(err, errDASessionUnavailable) {
			// Not counted: DirectAdmin did not answer, and that is not
			// the account's doing.
			http.Error(w, "Gniza could not verify your DirectAdmin session. "+
				"Ask your host to check the service.", http.StatusServiceUnavailable)
			return nil, false
		}
		s.daRefusals.refused(account)
		http.Error(w, "DirectAdmin did not accept this session. Sign in again.", http.StatusForbidden)
		return nil, false
	}
	if who.Username != account {
		// A real session, but somebody else's. The uid said one account
		// and DirectAdmin said another; neither is believed over the
		// other, and the page is not served.
		s.log.Warn("account interface: DirectAdmin session is another account's",
			"account", account, "session", who.Username, "type", who.UserType)
		s.daRefusals.refused(account)
		http.Error(w, "Open Gniza from inside DirectAdmin.", http.StatusForbidden)
		return nil, false
	}
	s.daRefusals.accepted(account)
	return r.WithContext(context.WithValue(r.Context(), daPrincipalKey{}, who)), true
}

// ListenDirectAdmin serves the operator's interface to DirectAdmin's
// plugin.
//
// It is a third socket rather than the root-only one widened. That one
// stays root-only: a connection to it means an operator who is already
// root, and that is what makes its mode an authorization. This one is
// owned by the service account DirectAdmin runs the plugin as, which is
// nobody in particular, so its mode only decides which door is used and
// the session decides the rest.
func (s *Server) ListenDirectAdmin(ctx context.Context, socketPath, owner string) error {
	// Before anything is created. A socket that refuses every request is
	// worse than a service that says why it did not start.
	if s.daSessions == nil {
		return fmt.Errorf("webui: %s needs a way to check DirectAdmin sessions", socketPath)
	}
	uid, gid, err := pluginOwner(owner)
	if err != nil {
		return err
	}

	// The directory admits root, who made it, and the plugin's account,
	// which is its group. Nobody else can so much as name what is in it.
	dir := filepath.Dir(socketPath)
	if err := prepareSocketDir(dir, 0o710); err != nil {
		return err
	}
	// The uid is left alone: root made this and root should keep it.
	if err := os.Chown(dir, -1, gid); err != nil {
		return fmt.Errorf("webui: give %s to %s: %w", dir, owner, err)
	}
	if err := os.Remove(socketPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("webui: remove stale socket: %w", err)
	}

	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		return fmt.Errorf("webui: listen on %s: %w", socketPath, err)
	}
	if err := os.Chown(socketPath, uid, gid); err != nil {
		_ = listener.Close()
		return fmt.Errorf("webui: give %s to %s: %w", socketPath, owner, err)
	}
	// Owner alone, and the owner is the plugin's account. The mode is
	// set after the chown: between the listen and here it is root's, and
	// root is the only one who could have reached it anyway.
	if err := os.Chmod(socketPath, 0o600); err != nil {
		_ = listener.Close()
		return fmt.Errorf("webui: secure socket: %w", err)
	}

	server := &http.Server{
		Handler:           s.directAdminAdminHandler(),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       60 * time.Second,
		// Browsing a snapshot waits on restic, which waits on the
		// network.
		WriteTimeout: 5 * time.Minute,
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	s.log.Info("directadmin interface listening", "socket", socketPath, "owner", owner)
	if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// pluginOwner resolves the account named in plugin.conf's admin_run_as.
//
// root is refused here for the same reason DirectAdmin refuses it there
// -- "Must not be uid=0 and must exist" -- and for one more: an owner of
// root would make this socket a second root-only socket wearing a
// different name, which is not what it is for.
func pluginOwner(owner string) (uid, gid int, err error) {
	if owner == "" {
		return 0, 0, errors.New("webui: the DirectAdmin socket has no account to belong to")
	}
	account, err := user.Lookup(owner)
	if err != nil {
		return 0, 0, fmt.Errorf("webui: %q is not an account on this server: %w", owner, err)
	}
	uid, err = strconv.Atoi(account.Uid)
	if err != nil {
		return 0, 0, fmt.Errorf("webui: %q has no usable uid: %w", owner, err)
	}
	gid, err = strconv.Atoi(account.Gid)
	if err != nil {
		return 0, 0, fmt.Errorf("webui: %q has no usable group: %w", owner, err)
	}
	if uid == 0 {
		return 0, 0, fmt.Errorf("webui: the DirectAdmin socket must not belong to root, and %q is", owner)
	}
	return uid, gid, nil
}

// directAdminAdminHandler is the operator's interface as the DirectAdmin
// plugin socket serves it: Handler with the file routes taken out, behind
// the session check. They are taken out after the query routing, which is
// where ?p=logs/download becomes /logs/download.
func (s *Server) directAdminAdminHandler() http.Handler {
	return s.requireDirectAdminAdmin(s.recoverPanics(s.route(refuseFiles(s.operatorMux()))))
}

// refuseFiles keeps the routes that answer with a file off the DirectAdmin
// plugin socket. The skin prints whatever a plugin answers inside its own
// page and drops the headers that made it a download, so the service log
// -- which carries text a customer chose -- or an archive would be read
// as markup in the administrator's DirectAdmin session. The pages do not
// link to them there; this is for the link typed or sent by someone else.
//
// The routes known to answer with a file are refused by name, and any
// other answer that names itself an attachment is refused as it is about
// to go out, so a file route added later is not served here by mistake.
func refuseFiles(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/logs/download", "/download":
			http.Error(w, refusedFile, http.StatusNotFound)
			return
		}
		next.ServeHTTP(&noAttachments{ResponseWriter: w}, r)
	})
}

const refusedFile = "Files are not downloaded through DirectAdmin; read them on the server."

// noAttachments turns an answer that names itself an attachment into a
// refusal before any of it is written.
type noAttachments struct {
	http.ResponseWriter
	started, refused bool
}

func (n *noAttachments) WriteHeader(code int) {
	if n.started {
		return
	}
	n.started = true
	header := n.Header()
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(header.Get("Content-Disposition"))), "attachment") {
		n.refused = true
		header.Del("Content-Disposition")
		header.Del("Content-Length")
		header.Set("Content-Type", "text/plain; charset=utf-8")
		n.ResponseWriter.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(n.ResponseWriter, refusedFile)
		return
	}
	n.ResponseWriter.WriteHeader(code)
}

func (n *noAttachments) Write(data []byte) (int, error) {
	if !n.started {
		n.WriteHeader(http.StatusOK)
	}
	if n.refused {
		return len(data), nil
	}
	return n.ResponseWriter.Write(data)
}
