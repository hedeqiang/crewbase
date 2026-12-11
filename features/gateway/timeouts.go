package gateway

import (
	"io"
	"net/http"
	"time"
)

// Timeouts. The server has no ReadTimeout or WriteTimeout: both are
// absolute deadlines for the whole exchange, which would cut the event
// stream and large uploads or downloads (a ReadTimeout even cancels the
// request context of a long handler once its body is read). Instead:
//
//   - headers: http.Server.ReadHeaderTimeout and MaxHeaderBytes;
//   - request bodies: a read deadline while the API reads the body, sized
//     by the route's body limit, then cleared so a long-running handler is
//     not cancelled;
//   - responses: a deadline per write (renewed on every Write and Flush),
//     so a client that stops reading frees the handler goroutine without
//     capping how long a large download or the event stream may take.
const (
	// minUploadRate stretches the deadline of larger bodies (uploads):
	// they get bodyReadTimeout plus their limit at this rate.
	minUploadRate  = 64 << 10 // bytes per second
	maxBodyTimeout = 30 * time.Minute
	// maxHeaderBytes caps request headers (net/http's default is 1 MiB).
	maxHeaderBytes = 64 << 10
)

// variables for tests
var (
	// bodyReadTimeout is how long a request body up to DefaultMaxBody may
	// take to arrive.
	bodyReadTimeout = 60 * time.Second
	// writeTimeout bounds each write of a response.
	writeTimeout = 30 * time.Second
)

// bodyTimeout is how long a body of at most limit bytes may take.
func bodyTimeout(limit int64) time.Duration {
	if limit <= DefaultMaxBody {
		return bodyReadTimeout
	}
	d := bodyReadTimeout + time.Duration(limit/minUploadRate)*time.Second
	return min(d, maxBodyTimeout)
}

// readBody reads at most limit+1 bytes of r's body under a read deadline.
// A body that does not arrive in time fails with os.ErrDeadlineExceeded.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	if r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}
	rc := http.NewResponseController(w)
	// unsupported (the relay's writer, tests): no deadline, as before
	if rc.SetReadDeadline(time.Now().Add(bodyTimeout(limit))) == nil {
		// cleared once read, so it can never cancel a handler that runs
		// longer (a read error on the connection cancels the request
		// context; net/http also clears it when the body hits EOF)
		defer rc.SetReadDeadline(time.Time{})
	}
	return io.ReadAll(io.LimitReader(r.Body, limit+1))
}

// deadlineWriter renews the connection's write deadline before every
// Write, WriteHeader and Flush.
type deadlineWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
	d  time.Duration
}

func withWriteDeadline(w http.ResponseWriter) http.ResponseWriter {
	return &deadlineWriter{ResponseWriter: w, rc: http.NewResponseController(w), d: writeTimeout}
}

func (w *deadlineWriter) renew() { _ = w.rc.SetWriteDeadline(time.Now().Add(w.d)) }

func (w *deadlineWriter) WriteHeader(code int) {
	w.renew()
	w.ResponseWriter.WriteHeader(code)
}

func (w *deadlineWriter) Write(b []byte) (int, error) {
	w.renew()
	return w.ResponseWriter.Write(b)
}

func (w *deadlineWriter) Flush() {
	w.renew()
	_ = w.rc.Flush()
}

// Unwrap lets http.ResponseController reach the connection.
func (w *deadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
