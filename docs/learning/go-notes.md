# Go notes

One entry per Go idea, added when it first appears in the code. Written for
someone who knows web APIs and JavaScript well.

## Errors are values

Go has no exceptions. A function that can fail returns its result **and** an
error, and the caller checks it on the next line:

```go
cfg, err := config.Load(os.Getenv)
if err != nil {
    return err
}
```

`error` is an ordinary value; `nil` means it worked. The repetition is the
point: every place something can fail is visible in the code.

Three tools cover almost everything:

- **Wrap** to add context while keeping the cause:
  `fmt.Errorf("insert package: %w", err)`. Messages then read like a path:
  `create package: insert audit event: ...`.
- **`errors.Is(err, store.ErrNotFound)`** asks "is it this specific error,
  possibly wrapped?". `ErrNotFound` is a *sentinel*: an error declared once as
  a variable so callers can recognise it.
- **`errors.As(err, &target)`** asks "is it an error of this type?" and gives
  it to you.

At the HTTP edge, the real error is logged and the client only gets a code and
a safe message. See `internalError` in `api/internal/httpapi/router.go`.

`defer` runs a call when the function returns, whichever `return` it is. It is
how things are released next to where they were opened: `defer rows.Close()`.

First seen: `api/internal/config/config.go`, `api/internal/store/store.go`.

## context.Context

A context travels down the call chain as the first parameter (`ctx`) of
anything that waits: a query, an upload, an HTTP call. It carries a "stop"
signal and optionally a deadline.

- `c.Request.Context()` is cancelled when the client disconnects. Passing it
  to the database means the query stops too, instead of running for nobody.
- `context.WithTimeout(ctx, time.Minute)` adds a deadline. Always
  `defer cancel()` to release its timer.
- `signal.NotifyContext(...)` in `main` is cancelled on Ctrl+C or
  `docker stop`, which starts the graceful shutdown.
- `context.WithoutCancel(ctx)` is the exception: clean-up that must happen
  even if the request was abandoned. `removeObject` uses it to delete an
  orphan object.

Compared with JavaScript, it plays the role of an `AbortSignal`, but it is
passed everywhere by convention.

First seen: `api/internal/store/store.go`, `api/cmd/api/main.go`.

## Gin compared with Express

Same model: a router, middleware, handlers.

| Express | Gin |
| --- | --- |
| `const app = express()` | `r := gin.New()` |
| `app.use(mw)` | `r.Use(mw)` |
| `app.get('/x/:id', (req, res) => {})` | `r.GET("/x/:id", func(c *gin.Context) {})` |
| `req.params.id`, `req.query.name` | `c.Param("id")`, `c.Query("name")` |
| `req.get('X-Header')` | `c.GetHeader("X-Header")` |
| `res.status(201).json(body)` | `c.JSON(201, body)` |
| `next()` | `c.Next()` (implicit when the middleware returns) |
| respond and do not call `next()` | `c.AbortWithStatusJSON(401, body)` |
| `express.Router()` with a prefix | `r.Group("/packages", middleware)` |

What differs:

- One object, `c`, holds both the request and the response.
- No `async`/`await`. Each request runs in its own goroutine (a very cheap
  thread), so a handler simply blocks on the database.
- The request body is a stream (`c.Request.Body`, an `io.Reader`) unless you
  read it. The upload handler never loads the file: it pipes it to the object
  store through a size limiter and a hash.
- JSON field names come from struct tags: `` `json:"file_name"` ``. A nil
  pointer becomes `null`.

First seen: `api/internal/httpapi/router.go`.

## Transactions

A transaction makes several SQL statements behave as one: all of them take
effect, or none.

```go
tx, err := s.pool.Begin(ctx)
if err != nil { return ... }
defer tx.Rollback(ctx)   // undo on every early return

// ... tx.Exec(...) three times ...

return tx.Commit(ctx)    // after this, Rollback does nothing
```

`CreatePackage` inserts the package, its encode job and the audit event this
way. Without it, a crash between two inserts could leave a package that no job
will ever pick up. The integration test proves it by making the third insert
fail and checking that the first two are gone.

The object store is not part of the transaction. So the handler orders its
work: store the bytes, then commit the rows, and delete the bytes if the commit
fails. An orphan object can be cleaned up; an orphan row pointing at nothing
would be a broken package.

First seen: `CreatePackage` in `api/internal/store/store.go`.

## Interfaces

An interface is a list of methods. Any type that has them fits, with no
`implements` keyword.

```go
type ObjectStore interface {
    Put(ctx context.Context, key string, body io.Reader) error
    Delete(ctx context.Context, key string) error
}
```

Interfaces are declared by the code that *uses* them. The handlers ask for
this small interface; the real S3 store fits, and so does the in-memory fake
in the tests. That is how the handler tests run with no database and no object
store.

`io.Reader` (one method, `Read`) is the most used one. Files, HTTP bodies and
hashes all connect through it, which is what makes the streaming upload a
chain of three small pieces.

First seen: `api/internal/httpapi/router.go`.

## Pointers, briefly

- `&x` is the address of `x`; `*p` is the value a pointer points to.
- A pointer field (`*string`) can be `nil`: that is how a NULL column or a
  JSON `null` is represented.
- `Scan(&pkg.ID, ...)` needs addresses so it can write into the variables.
- Methods on `*Store` share one Store; nothing is copied.

## Project layout

- `cmd/api/main.go`: the program. It reads the config and wires the parts.
- `internal/...`: libraries that only this module may import.
  `config`, `store` (PostgreSQL), `objectstore` (S3), `httpapi` (Gin),
  `status` (the lifecycle).
- `migrations/`: the SQL files, embedded into the binary with `//go:embed`
  and applied at start-up.
- `*_test.go`: tests, next to the code they test.

## The Dockerfile stages

`api/Dockerfile` has two stages; only the last one becomes the image.

1. **build** (`golang:1.27-alpine`): has the Go toolchain. It downloads the
   dependencies (a cached step while `go.mod` is unchanged), then compiles a
   static binary for the target platform. It runs on the build machine's own
   CPU and cross-compiles, which is faster than emulation.
2. **runtime** (`alpine:3.23`): a minimal Linux with a non-root user and the
   one binary copied from the build stage. About 40 MB, with no compiler and
   no source code.

`docker buildx build --platform linux/amd64,linux/arm64 api` builds both
architectures from the same file.
