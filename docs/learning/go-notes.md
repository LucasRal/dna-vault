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

## Running another program: os/exec

The worker runs the Rust codec the way a shell would, with `os/exec`:

```go
ctx, cancel := context.WithTimeout(ctx, r.Timeout)
defer cancel()

cmd := exec.CommandContext(ctx, r.Path, "encode", in, out)
var stderr bytes.Buffer
cmd.Stderr = &stderr
err := cmd.Run()   // start it and wait
```

- **Arguments are a list, not a string.** No shell is involved, so a strange
  file name can never be read as a command.
- **The context is the timeout.** When it expires, Go kills the process.
- **stderr goes into a buffer**, so a failure can be saved with the codec's
  own words.
- **Three ways to fail, told apart after `Run`:** the deadline passed
  (`ctx.Err()` is `DeadlineExceeded`); the program exited with a non-zero code
  (`errors.As(err, &exitErr)` with `*exec.ExitError`); or it never started
  (anything else).

The first two mean "the codec said no": the package fails. The third means our
set-up is wrong, so the job is left to be retried. That distinction is why
`codec.Error` is its own type.

First seen: `api/internal/codec/codec.go` (lesson 2.3).

## The ticker loop

A background process that does something every second:

```go
ticker := time.NewTicker(w.PollEvery)
defer ticker.Stop()

for {
    w.tick(ctx)

    select {
    case <-ctx.Done():
        return nil
    case <-ticker.C:
    }
}
```

`ticker.C` is a channel that receives a value at each interval. `select` waits
on several channels and continues with whichever is ready first. Here: the next
tick, or the request to stop.

The JavaScript equivalent is `setInterval`, with two differences. The loop is
ordinary sequential code, so a round that takes three seconds simply delays the
next one: rounds never overlap. And stopping is part of the loop, not a
separate `clearInterval` somewhere else.

First seen: `Run` in `api/internal/worker/worker.go`.

## Context cancellation, and when not to follow it

`ctx.Done()` is a channel that closes when the context is cancelled.
`ctx.Err()` is `nil` until then. Cancellation flows downward: cancel a context
and everything derived from it is cancelled too.

In the worker, the context from `signal.NotifyContext` is cancelled by Ctrl+C
or `docker stop`. Three places react, each differently:

| Where | What it does on shutdown |
| --- | --- |
| The `select` in `Run` | Leaves the loop |
| `for ctx.Err() == nil` in `tick` | Does not start another job |
| The job in progress | **Keeps going**, on `context.WithoutCancel(ctx)` with its own timeout |

The third is deliberate. A half-done job dropped at shutdown would stay claimed
until it goes stale, minutes later. Finishing it takes under a second, well
inside the ten seconds Docker allows before it kills a container.

So graceful shutdown means: stop taking new work, finish what is in hand, exit
with code 0.

First seen: `RunOnce` in `api/internal/worker/worker.go`.

## Goroutines, WaitGroup and Mutex

`go f()` runs `f` concurrently. The tests use it to act as two workers at once:

- `sync.WaitGroup` waits for a set of goroutines to finish (`Add`, `Done`,
  `Wait`).
- `sync.Mutex` lets one goroutine at a time touch shared data (`Lock`,
  `Unlock`). A plain map is not safe to write from two goroutines.
- Closing a channel releases everyone waiting on it at once, which is how the
  test starts eight claims at the same instant.

The production code needs none of this for exclusivity: PostgreSQL's row locks
do that job. The worker itself runs one job at a time.

First seen: `api/internal/store/jobs_integration_test.go`.

## Functions as arguments

`inTx` runs a function inside a transaction and commits or rolls back depending
on what it returns:

```go
return s.inTx(ctx, func(tx pgx.Tx) error {
    // several statements...
    return nil // commit; any error rolls everything back
})
```

It is the same idea as passing a callback in JavaScript, and it keeps
begin/commit/rollback in one place instead of in every function.

First seen: `api/internal/store/jobs.go`.

## The three stages of the worker image

`api/Dockerfile.worker` builds an image that holds two programs written in two
languages. It is built from the repository root, because it needs both
`codec/` and `api/`.

1. **codec** (`rust:1.100-alpine`): compiles the Rust codec into one static
   file. The Alpine variant links against musl, so the result runs on any
   Linux. Cache mounts keep downloaded crates and compiled dependencies between
   builds.
2. **worker** (`golang:1.27-alpine`): compiles the Go worker, exactly like the
   API's build stage.
3. **runtime** (`alpine:3.23`): a minimal Linux, a non-root user, and the two
   programs copied in with `COPY --from=<stage>`. About 32 MB. Neither
   compiler and no source code ship.

The Go stage cross-compiles on the build machine's own CPU. The Rust stage runs
on the target CPU, so building for the other architecture goes through
emulation: slower, but with nothing extra to configure.

## Pull, not push: why the lab asks for its work

There are two ways to get a job from the platform to the lab.

- **Push:** the platform calls the lab. The lab must then listen on a port the
  platform can reach, and run code that parses whatever arrives.
- **Pull:** the lab calls the platform on a timer and asks "anything for me?".
  The lab only makes outgoing calls.

This project only pulls (rule 2), because of what each one costs the lab:

| | Push | Pull |
| --- | --- | --- |
| The lab must accept incoming connections | Yes | No |
| The platform must know the lab's address | Yes | No |
| If the platform is taken over | The attacker has a line into the lab | The attacker can only offer jobs, and a person still has to approve each one |
| The price | None | A delay of up to one poll interval |

In the code this shows as an asymmetry. The lab has `API_URL`. The API has no
setting for the lab at all, only `LAB_TOKEN`, a secret it checks on requests
the lab makes. `api/internal/config/rule2_test.go` reads every Go file of the
api module and fails if a lab setting or address appears. It caught one on its
first run: an example URL in a comment.

First seen: `api/internal/httpapi/lab.go` and `lab/internal/platform/client.go`
(lesson 3.1).

## html/template and escaping

The operator page is rendered on the server with `html/template`:

```go
//go:embed page.html
var pageHTML string

var page = template.Must(template.New("page").Parse(pageHTML))
...
page.Execute(w, data)
```

In the template, `{{.LastError}}` prints a field, `{{range .Waiting}}` loops,
`{{if .Busy}}` branches.

The important part is what you do not write. `html/template` knows the HTML
around every `{{value}}` and escapes the value for that exact spot:

| Where the value lands | What happens to `<script>` |
| --- | --- |
| Text: `<p>{{.LastError}}</p>` | Becomes `&lt;script&gt;` |
| Attribute: `value="{{.X}}"` | Quotes are escaped too |
| URL: `action="/jobs/{{.ID}}/approve"` | Escaped as part of a URL |

So a message that came over the network is shown as text and can never run in
the operator's browser. In React, JSX does the same for text. The difference
from `text/template` (same syntax, no escaping) is the reason to never use that
one for HTML.

`template.Must` stops the program at start-up if the template is broken.
`//go:embed` copies the file into the binary at build time.

First seen: `lab/internal/operator/operator.go`.

## The goroutine + mutex shape

The lab does two things at once, and both use the same waiting list:

```
poller goroutine  --adds jobs-->   +---------------------+
                                   | Station             |
page request      --reads list-->  |   mu      sync.Mutex|
page request      --approves-->    |   waiting map       |
                                   +---------------------+
```

A Go map must not be touched by two goroutines at the same time. The mutex is
the lock: `Lock()` lets one goroutine in, the others wait until `Unlock()`.

```go
func (s *Station) begin(jobID string) (platform.Job, error) {
    s.mu.Lock()
    defer s.mu.Unlock()
    w, found := s.waiting[jobID]
    if !found { return platform.Job{}, ErrNotWaiting }
    if w.Busy { return platform.Job{}, ErrBusy }
    w.Busy = true
    return w.Job, nil
}
```

Three habits:

1. **Keep the mutex next to what it protects**, and only touch that data in
   small methods that lock, work, unlock.
2. **Never hold the lock during slow work.** `Approve` locks to mark the job
   busy, unlocks, downloads and writes for as long as it takes, then locks
   again to record the result. Holding it throughout would freeze the page and
   the poller.
3. **Check and change in one locked step.** `begin` reads `Busy` and sets it
   under the same lock, so of two clicks arriving together exactly one wins.

Hand out copies, not the map: `Waiting()` returns a new slice, because the
caller reads it after the lock is released.

`go test -race` runs the tests with a detector that reports any unprotected
shared access. The lab's tests pass under it.

First seen: `lab/internal/station/station.go`.

## The standard library's router

The lab uses no web framework. Since Go 1.22, `net/http` routes on method and
path placeholders by itself:

```go
mux := http.NewServeMux()
mux.HandleFunc("GET /{$}", h.show)                    // the root, exactly
mux.HandleFunc("POST /jobs/{id}/approve", h.approve)  // r.PathValue("id")
```

A handler is `func(w http.ResponseWriter, r *http.Request)`: two objects, where
Gin has one `c`. Middleware is a function that takes a handler and returns a
handler (`requirePassword`). A wrong method gets 405 automatically.

The API keeps Gin; the lab shows the same ideas with nothing added. That also
means the lab's module has no dependency to audit.

First seen: `lab/internal/operator/operator.go`.

## Writing a file all or nothing

`vault.Save` writes to a temporary file in the same folder, forces it to disk
(`Sync`), then renames it to its final name. A rename within one disk is a
single step: the final name either does not exist or holds the whole file. A
download that is cut half-way leaves nothing behind that looks like a sequence.

First seen: `lab/internal/vault/vault.go`.

## Why verify before delete

After the purge, the lab's vault holds the only copy of the customer's file.
Deleting is the one step in the whole lifecycle that cannot be undone, so it
comes last, and only on evidence.

"The lab said done" is not evidence. The evidence is:

1. the lab reads the sequence back **from its vault** (not the bytes it just
   downloaded, which would only prove the download worked);
2. the worker runs that read through the real decoder;
3. the SHA-256 of the result equals the one the browser sent at upload.

The two outcomes are deliberately lopsided:

| The check says | What happens |
| --- | --- |
| Any doubt (does not decode, or decodes to other bytes) | The package fails. **Nothing is deleted.** |
| A match | The upload, the design and the read are deleted, and only then is the package `vaulted` |

The e2e run proves the second row of doubt for real: it swaps a design for a
valid design of other bytes. The read-back decodes cleanly, to the wrong file,
and only the comparison with the upload's checksum catches it.

The general rule: put the irreversible step last, and make it depend on a
check of the thing you are about to rely on.

First seen: `verify` in `api/internal/worker/verify.go` (lesson 3.2).

## Idempotency: safe to run again

An operation is **idempotent** when doing it twice leaves the same result as
doing it once. `x = 5` is idempotent; `x = x + 1` is not.

It matters because the worker can die at any line. The stale-claim rule then
gives the same job to a new attempt, which starts again from the top. So every
step of the verify job is written to be harmless the second time:

| Step | Why repeating it is safe |
| --- | --- |
| 1. Check the read | Skipped when the job says it already passed |
| 2. Record "verified" | One row update in a transaction |
| 3. Delete three objects | Deleting a missing object succeeds |
| 4. Record the purge | One transaction: all of it or none |

Two techniques are at work.

**Phrase the operation as a goal, not an action.** `Delete` means "make sure
no object is under this key", not "remove it and complain if it was not there".
The object store here answers 204 either way; some answer 404 `NoSuchKey`, and
the code treats that as success too. But only that: "access denied" or "no such
bucket" mean we do not know the object is gone, and stay errors.

**Write down a decision before acting on it.** Once a delete has happened, the
check can no longer be redone, because its inputs may be gone. So `verified_at`
is saved first. A retry reads it and goes straight to finishing the clean-up.
Without that note, a crash between two deletes would leave a package that can
neither be verified again nor vaulted.

The same idea appears on the lab's side: reporting a job done twice is
accepted, and pressing Approve again after a failure repeats every step with
the same result.

A test for it does the thing twice on purpose:
`TestACrashAfterTheFirstDeleteIsRetriedAndEndsVaulted` makes the second delete
fail, runs the job again, and checks that it ends vaulted with the decoder
having run once in total.

First seen: `api/internal/worker/verify.go` and `Delete` in
`api/internal/objectstore/objectstore.go`.

## Testing a client against a stand-in server

`httptest.NewServer` starts a real HTTP server on a local port, inside the
test. Point the real client at it and you test the real request and response
handling, with no mocking library:

```go
srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
    w.WriteHeader(http.StatusNotFound)
    io.WriteString(w, `<Error><Code>NoSuchKey</Code>...</Error>`)
}))
t.Cleanup(srv.Close)
```

That is how the object store's `Delete` is tested for an answer the real store
in this project never gives (404), and how the lab's platform client is tested.

First seen: `api/internal/objectstore/objectstore_test.go`.

## Why recovery is gated

Asking for a file back does not read anything. `POST /packages/{id}/recovery`
writes a request row, moves the package to `recovery_requested` and queues a
read job, in one transaction. It answers **202 Accepted**: "recorded, not
done".

Three independent things must then line up before the customer has a file:

| Gate | Who holds it | Where it is checked |
| --- | --- | --- |
| The customer's token | The customer | The API, on the request |
| The operator's approval | A person inside the lab | The lab's own page; the platform cannot reach it |
| The encryption key | The customer's browser | Nowhere on the server: without it the result is noise |

So no single stolen secret is enough. A stolen customer token can ask, but the
operator sees the request and what comes out is still encrypted. A platform
that is taken over can queue a read job, but cannot make the lab act on it,
because the lab pulls its jobs and writes or reads only on approval.

Two smaller gates are in the status rules: only a package that is in the vault
can be requested (409 otherwise), and only one request can be open at a time
(the database also has a unique index for that).

A refused read does not fail the package. The DNA is still in the vault, so
the package returns to `vaulted`, the reason is kept on the request row, and
the customer can ask again.

First seen: `RequestRecovery` in `api/internal/store/recovery.go` (lesson 4.1).

## How the lab's Dockerfile reuses the codec

The lab needs the codec program for one thing: `codec corrupt`, to imitate the
errors of a sequencing machine on a read. The worker needs it to encode and
decode. Both images are built from the repository root, and both begin with
the same stage, line for line:

```dockerfile
FROM rust:1.100-alpine AS codec
RUN apk add --no-cache musl-dev
WORKDIR /src
COPY codec/ ./
RUN ... cargo build --release --locked --bin codec ...
```

Docker caches every build step under a key made of the instruction's text and
the content of the files it uses. Same steps over the same files means the
same key: the codec is compiled once, and the second image's build log shows
`CACHED` for every line of that stage.

Each image then takes only what it needs with `COPY --from=codec`. Neither
ships the Rust compiler or the source.

Two consequences to remember:

- Change the stage in **both** Dockerfiles, or each image compiles its own
  copy (still correct, only slower).
- The root `.dockerignore` decides what a build can see. It leaves out `docs`,
  `portal`, test files and `codec/target`, so editing those never invalidates
  the cache.

The lab's Go code still shares nothing with the platform's: it has its own
small runner for the program (`lab/internal/codec`).

First seen: `lab/Dockerfile` and `api/Dockerfile.worker`.

## Checking a number that came from a form

The operator types the error rate in percent. Three habits from that handler:

- **Check on the server.** `min` and `max` in the HTML help the operator; they
  protect nothing, because a request can be sent without the page.
- **Refuse NaN on purpose.** `strconv.ParseFloat("NaN")` succeeds, and every
  comparison with NaN is false. So `value < 0 || value > 10` lets NaN through.
  Written the other way round, `!(value >= 0 && value <= 10)`, it is refused.
- **Convert units in one place.** The form speaks percent; the codec and the
  API speak shares of 1. The division by 100 happens once, in `readOptions`.

`strconv.ParseUint(text, 10, 32)` parses a whole number and refuses anything
that does not fit in 32 bits, a minus sign included.

First seen: `readOptions` in `lab/internal/operator/operator.go`.

## How rule 5 is enforced at each step

Rule 5: a failed decode is a failure; corrupted data is never delivered. No
single check carries it. Each step refuses, on its own, to pass on bytes it is
not sure of, so a wrong byte would have to get past all of them.

| Step | Where | What it refuses |
| --- | --- | --- |
| 1. Repair | codec, `repair_with_report` | One block beyond repair: an error, and no bytes at all, even from the good blocks |
| 2. Embedded checksum | codec, `unwrap_payload` | Repaired bytes whose SHA-256 differs from the one stored in the sequence |
| 3. No output file | codec, `main.rs` | On any error the output file is never written; the exit code is 1 |
| 4. Upload's checksum | worker, `decode` | Output whose SHA-256 differs from the one the browser sent at upload |
| 5. Nothing stored | worker, `decode` | On a failure there is no `Put`: no partial file ever exists on the platform |
| 6. Database | `recovery_requests` constraint | A file pointer on a request that is not `restored` |
| 7. Status gate | API, `RestoredFile` | A download in any status but `restored` |
| 8. Check, then send | API, `download` | A stored copy that no longer hashes to the upload's checksum |
| 9. In the browser | portal (block D5) | Bytes that the key does not authenticate |

Three ideas run through the table:

- **Two independent checksums.** Step 2 uses a checksum that went through the
  codec; step 4 uses one that never did. A codec that is wrong in a consistent
  way passes the first and fails the second.
- **Binary outcomes.** Every step returns either the exact bytes or an error.
  There is no "mostly recovered" value to hand on, so there is nothing to
  deliver by mistake.
- **Failure still tells you something.** The report (blocks, corrected bytes,
  failed blocks) travels on the failure path too. It holds three counts and
  never a byte of the file.

A failed recovery does not fail the package. The read was bad; the DNA is what
it was. The package returns to `vaulted` and can be requested again.

First seen: the comment on `decode` in `api/internal/worker/decode.go`, and
`download` in `api/internal/httpapi/download.go` (lesson 4.2).

## Struct tags and JSON

```go
type DecodeReport struct {
	Blocks         int `json:"blocks"`
	CorrectedBytes int `json:"corrected_bytes"`
	FailedBlocks   int `json:"failed_blocks"`
}
```

The text in backquotes is a tag. `encoding/json` reads it to name each field:
`json.Marshal` writes the struct as JSON, `json.Unmarshal` fills it from JSON.
Without a tag the key would be the Go name, `CorrectedBytes`.

It is the same idea as serde's derive in Rust, with one difference: Go reads
the tags while the program runs (reflection), Rust writes the code at compile
time. A typo in a Go tag is not a compile error; a test catches it.

A pointer field (`*DecodeReport`) becomes `null` in JSON when it is nil, which
is how "no report yet" is written.

Two struct types with the same fields convert into each other with
`store.DecodeReport(report)`. The codec package and the store package each
have their own type and neither imports the other.

First seen: `DecodeReport` in `api/internal/store/decode.go`.

## Delete after delivery, and a deadline for what nobody collects

A restored file is the customer's data. It exists on the platform for as short
a time as possible, and two things end it:

- **The download.** The handler sends the bytes, then deletes the copy, then
  records it. A missing object counts as deleted, so two downloads at the same
  moment do not trip over each other.
- **The deadline (`RESTORE_TTL`, 1 hour by default).** The end date is written
  when the file is restored. On every tick the worker lists the files past
  their date, deletes each one, and only then records it.

The order "delete, then record" is the same as in the purge: the database must
never say "gone" about something that is still there. If the delete fails, the
row still points at the file and the next tick tries again.

The clean-up after a response uses `context.WithoutCancel`: the request's
context ends when the customer's connection closes, and the delete must not be
cancelled with it.

First seen: `download` in `api/internal/httpapi/download.go`, `cleanUp` in
`api/internal/worker/decode.go`.

## Accepting an id chosen by the caller

The upload can carry an `id` chosen by the browser, so that the key file can
name its package before anything is sent. A value from outside that ends up in
a storage path needs two checks, in this order:

1. **Its form.** Only a canonical lower-case UUID passes (a regular
   expression), so it can never be read as a path such as `../other`.
2. **Its use, before writing anything.** The object key is `uploads/<id>`. If
   the id is already taken, storing first would overwrite the other package's
   file. So the handler asks the database first and answers 409.

The database's primary key is the final guard for two uploads at the same
moment: the insert of the loser fails with PostgreSQL's code `23505` (unique
violation), recognised with `errors.As` and `*pgconn.PgError`. In that case
the handler does **not** delete the object, because it now belongs to the
other package.

First seen: `upload` in `api/internal/httpapi/packages.go`, `CreatePackage` in
`api/internal/store/store.go` (lesson 5.1).

## A rule in two places: the code and the database

"A verified package never fails" is enforced twice:

- in Go, `movePackage` refuses the move to `failed` when `verified_at` is
  set, and `RequeueStaleJobs` requeues such a job whatever its attempt count;
- in PostgreSQL, a `CHECK` constraint refuses a row that is both `failed` and
  verified.

The code gives a clear error and the right behaviour (retry). The constraint
costs one line and holds even for code written later that forgets the rule,
or for a manual `UPDATE`. For a rule whose breach loses track of a stored
file, both are worth having.

Also new in the same query: `FOR UPDATE OF j SKIP LOCKED`. With a `JOIN`,
plain `FOR UPDATE` locks the rows of every table in the query; `OF j` locks
only the jobs.

First seen: `api/migrations/00006_verified_never_fails.sql`,
`RequeueStaleJobs` in `api/internal/store/jobs.go` (fix after lesson 5.1).

## Labels: `continue` for the outer loop

`continue` moves on to the next round of the innermost loop. To skip the rest
of an OUTER loop's round from inside an inner one, name the outer loop with a
label and write `continue label`:

```go
packages:
	for _, failed := range due {
		for _, key := range failed.Keys {
			if err := w.Objects.Delete(ctx, key); err != nil {
				continue packages // this package is not recorded as purged
			}
		}
		// reached only if every delete worked
	}
```

First seen: `deleteFailedPackages` in `api/internal/worker/decode.go`.

## `json.RawMessage`: JSON passed through untouched

An audit event's detail is stored as JSON in PostgreSQL and sent as JSON to
the portal. Decoding it into Go values only to encode it again would be
wasted work, and would need a type for every kind of detail.
`json.RawMessage` is a `[]byte` that the JSON encoder writes as it is:

```go
type Event struct {
	Action string
	Detail json.RawMessage // already JSON; sent unchanged
}
```

Also here: `make([]eventJSON, 0, len(events))` gives an empty slice that is
not nil. A nil slice is encoded as `null`, an empty one as `[]`, and a client
that loops over the list wants `[]`.

First seen: `api/internal/store/events.go`, `api/internal/httpapi/events.go`
(lesson 5.2).

## Asking instead of doing: the discard job

A failed verification leaves a sequence in the lab's vault. The platform
cannot delete it: it has no address for the lab (rule 2). So it does the only
thing it can do towards the lab: it leaves a job, and waits for the lab to
come and get it. The pattern is the same as for a write, in the other
direction of intent: "please delete" instead of "please store".

Three things to notice in the code.

- **Same transaction** (`FailVerify` in `api/internal/store/jobs.go`). The
  package becomes `failed` and the `discard` job is inserted inside one
  `inTx`. If the insert fails, the package is not failed either, and the
  verify job is retried. There is no state where a failed package has a
  sequence nobody was asked to remove.
- **A new value in a CHECK list** (`api/migrations/00007_discard_job.sql`). A
  constraint cannot be edited: the migration drops it and adds it again with
  the longer list. Both statements run in the migration's transaction.
- **A small interface grows by one method** (`Vault` in
  `lab/internal/station/station.go` gains `Delete`). The station still names
  only what it uses; the real vault and any test fake must now have it, and
  the compiler says so if one does not.

`Delete` treats a missing file as success. A request that means "make sure it
is gone" can then be repeated safely: if the lab deletes the file and the
report to the platform is lost, the operator approves again, nothing is left
to delete, and the report goes through. A repeatable operation like this is
called idempotent.

A nullable JSON field: the job's `reason` is `*string` on both sides. Without
`omitempty`, a nil pointer is sent as `null`, so the field is always present
and the contract can list it as required.

## A reader that wraps a reader: the print simulation

`io.Reader` is one method, `Read`. Any type with that method can stand where
a reader is expected. The print simulation (`lab/internal/station/print.go`)
uses this: `printer` holds the design's reader and has its own `Read`, which
passes the bytes on, counts the strands that went through, and waits when the
copy is ahead of its schedule. `vault.Save` receives it as a plain reader and
does not know it is there.

Three things follow from that shape.

- **The bytes cannot change.** The printer only looks at them on the way
  through. A test reads a design through it and compares the result.
- **The vault's guarantee is kept.** `Save` still writes to a temporary file
  and renames it at the end, so during a print the vault holds nothing of
  that package.
- **Time is a parameter.** The printer gets its clock (`now`) and its wait
  (`pause`) as functions. The program passes the real ones; the tests pass
  their own, so a "10 second" print is tested in no time, and a test can look
  at the vault in the middle of a print.

On the page, Print and Preview are sent by the script (`fetch`) so the page
stays and the refresh can show the progress. They remain ordinary forms: the
same POST works without the script, and with `curl`.

The preview of a write job fetches the design from the platform. It is a
POST, because a GET must never set off a request to the platform, and it
runs only on the operator's click: polling never fetches a design.
