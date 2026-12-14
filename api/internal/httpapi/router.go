// Package httpapi is the HTTP side of the API: routes, authentication, and the
// translation between HTTP and the store. The contract is api/openapi.yaml.
package httpapi

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"dna-vault/api/internal/store"
	"dna-vault/api/internal/usertoken"
)

// PackageStore is what the handlers need from the database.
//
// GO (interfaces, used for testing): the handlers depend on this list of
// methods, not on the real *store.Store. The real one fits because it has
// these methods; so does the fake in the tests. Nothing has to "implement"
// the interface by name. Interfaces are declared by the code that uses them.
type PackageStore interface {
	Ping(ctx context.Context) error
	PackageIDTaken(ctx context.Context, id string) (bool, error)
	CreatePackage(ctx context.Context, p store.NewPackage) (store.Package, error)
	ListPackages(ctx context.Context, owner string) ([]store.Package, error)
	GetPackage(ctx context.Context, owner, id string) (store.Package, error)
	PackageEvents(ctx context.Context, owner, id string) ([]store.Event, error)
	RequestRecovery(ctx context.Context, owner, id string) (store.Recovery, error)
	RestoredFile(ctx context.Context, owner, id string) (store.RestoredFile, error)
	FinishDownload(ctx context.Context, recoveryID string) error

	// The lab's side (lab.go).
	ClaimLabJob(ctx context.Context) (store.LabJob, error)
	LabJobDesignKey(ctx context.Context, jobID string) (string, error)
	LabJobKind(ctx context.Context, jobID string) (string, error)
	SetLabJobReads(ctx context.Context, jobID, key string, read *store.ReadInfo) error
	CompleteLabJob(ctx context.Context, jobID string) error
	FailLabJob(ctx context.Context, jobID, reason string) error
}

// ObjectStore is what the handlers need from the object store.
type ObjectStore interface {
	Put(ctx context.Context, key string, body io.Reader) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// UserVerifier checks a signed-in user's access token and returns the
// user's id. The real one is *usertoken.Verifier.
type UserVerifier interface {
	Verify(ctx context.Context, token string) (subject string, err error)
}

// Deps is everything the router needs, handed over by main (or by a test).
type Deps struct {
	Store   PackageStore
	Objects ObjectStore
	// Users is set when users sign in (AUTH_MODE=oidc). When it is nil, the
	// customer routes take CustomerToken and every file belongs to "demo".
	Users          UserVerifier
	CustomerToken  string
	LabToken       string
	MaxUploadBytes int64
}

// demoOwner is the owner of every package when nobody signs in: one shared
// token, one shared list of files. When users sign in, the owner is the
// user's id from their token (see requireUser and owner).
const demoOwner = "demo"

// ownerKey is where the middleware leaves the owner for the handlers.
const ownerKey = "owner"

// owner is whose files this request may touch. Every query of the store
// takes it, so a user can only ever reach rows that carry their own id:
// someone else's package answers 404, exactly like one that does not exist.
func owner(c *gin.Context) string {
	return c.GetString(ownerKey)
}

// NewRouter builds the HTTP handler with every route.
//
// GIN vs EXPRESS: the shape is the same. A router, middleware that runs before
// handlers, and handlers that receive one context object.
//
//	Express                         Gin
//	const app = express()           r := gin.New()
//	app.use(mw)                     r.Use(mw)
//	app.get('/x/:id', (req,res)=>)  r.GET("/x/:id", func(c *gin.Context) {})
//	req.params.id                   c.Param("id")
//	req.query.name                  c.Query("name")
//	req.get('X-Header')             c.GetHeader("X-Header")
//	res.status(201).json(body)      c.JSON(201, body)
//	next()                          c.Next()   (implicit if you just return)
//	return res.status(401)...       c.AbortWithStatusJSON(401, body)
//
// Two differences matter. `c` is one object for both request and response.
// And each request runs in its own goroutine (a lightweight thread), so a
// handler may block on the database without holding up other requests: there
// is no async/await.
func NewRouter(deps Deps) *gin.Engine {
	gin.SetMode(gin.ReleaseMode) // no debug banner; errors are logged by us
	r := gin.New()
	r.Use(gin.Recovery()) // a panic in a handler becomes a 500, not a crash

	// Unknown paths answer in the shared error format too.
	r.NoRoute(func(c *gin.Context) {
		writeError(c, http.StatusNotFound, "not_found", "No such endpoint.")
	})

	// GO: `h` is a pointer to a struct holding the dependencies. Its methods
	// are the handlers; `h.upload` passes the method itself as a value.
	h := &handlers{deps: deps}

	r.GET("/healthz", h.health)

	// A group shares a path prefix and middleware: everything under /packages
	// requires the customer token, or a signed-in user. Never both: with
	// sign-in on, the shared token would be a way around it.
	customer := requireToken(deps.CustomerToken, demoOwner)
	if deps.Users != nil {
		customer = requireUser(deps.Users)
	}
	packages := r.Group("/packages", customer)
	packages.POST("", h.upload)
	packages.GET("", h.list)
	packages.GET("/:id", h.get)
	packages.GET("/:id/events", h.events)
	packages.GET("/:id/design-preview", h.designPreview)
	packages.POST("/:id/recovery", h.requestRecovery)
	packages.GET("/:id/download", h.download)

	// The lab's door: another prefix, another token. Every route here is
	// something the LAB asks for. There is no code anywhere in this module
	// that opens a connection towards the lab.
	lab := r.Group("/lab/jobs", requireToken(deps.LabToken, ""))
	lab.POST("/claim", h.labClaim)
	lab.GET("/:id/design", h.labDesign)
	lab.PUT("/:id/reads", h.labReads)
	lab.POST("/:id/complete", h.labComplete)
	lab.POST("/:id/fail", h.labFail)

	return r
}

type handlers struct {
	deps Deps
}

// health answers 200 when the API can reach its database.
func (h *handlers) health(c *gin.Context) {
	// c.Request.Context() is the context of this request: it is cancelled if
	// the client disconnects. Passing it on makes the query stop too.
	if err := h.deps.Store.Ping(c.Request.Context()); err != nil {
		slog.Error("health check failed", "error", err)
		writeError(c, http.StatusServiceUnavailable, "internal", "The database is not reachable.")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// requireUser returns a middleware that lets a request through only with
// the access token of a signed-in user, and notes whose files it may touch.
//
// The token is checked here, by this API, on every request: its signature,
// who issued it, who it is for, and its expiry (package usertoken). The
// portal having accepted the user is not enough; the API trusts what it
// verifies itself.
func requireUser(users UserVerifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		given, _ := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		subject, err := users.Verify(c.Request.Context(), given)
		switch {
		case errors.Is(err, usertoken.ErrUnavailable):
			// We could not check: say so. A 401 would sign the user out
			// for an outage that is ours.
			slog.Error("user token not checked", "error", err)
			writeError(c, http.StatusServiceUnavailable, "identity_unavailable", "Sign-in cannot be checked right now. Try again in a moment.")
		case err != nil:
			// The reason goes to our log, never the token itself.
			slog.Info("user token refused", "reason", err.Error())
			writeError(c, http.StatusUnauthorized, "unauthorized", "A valid bearer token is required.")
		default:
			c.Set(ownerKey, subject)
			c.Next()
		}
	}
}

// requireToken returns a middleware that lets a request through only with
// `Authorization: Bearer <token>`, and notes whose files it may touch (the
// lab's door has no owner).
//
// GO: a function that returns a function. The inner one "closes over" token:
// it keeps using it after requireToken has returned.
func requireToken(token, as string) gin.HandlerFunc {
	return func(c *gin.Context) {
		given, found := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
		// ConstantTimeCompare takes the same time whether the first or the
		// last character differs, so response times reveal nothing about the
		// token.
		if !found || subtle.ConstantTimeCompare([]byte(given), []byte(token)) != 1 {
			writeError(c, http.StatusUnauthorized, "unauthorized", "A valid bearer token is required.")
			return
		}
		c.Set(ownerKey, as)
		c.Next()
	}
}

// writeError sends the one error format of the API and stops the request.
func writeError(c *gin.Context, status int, code, message string) {
	// gin.H is a shortcut for map[string]any, for building JSON in place.
	c.AbortWithStatusJSON(status, gin.H{
		"error": gin.H{"code": code, "message": message},
	})
}

// internalError logs the real error for us and tells the client only that
// something went wrong: internal details are not the client's business.
func internalError(c *gin.Context, what string, err error) {
	slog.Error(what, "error", err, "path", c.FullPath())
	writeError(c, http.StatusInternalServerError, "internal", "Something went wrong on the platform.")
}
