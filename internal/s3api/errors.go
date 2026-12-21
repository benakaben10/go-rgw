package s3api

import (
	"encoding/xml"
	"net/http"
	"strconv"
)

// apiError la loi S3 tra ve dang XML.
type apiError struct {
	Status  int
	Code    string
	Message string
}

var (
	errNotImplemented = apiError{http.StatusNotImplemented, "NotImplemented", "A header or query you provided implies functionality that is not implemented."}
	errNoSuchKey      = apiError{http.StatusNotFound, "NoSuchKey", "The specified key does not exist."}
	errNoSuchBucket   = apiError{http.StatusNotFound, "NoSuchBucket", "The specified bucket does not exist"}
	errDeleteDenied   = apiError{http.StatusForbidden, "AccessDenied", "Objects in this bucket are removed only by the retention rule."}
	errMissingLength  = apiError{http.StatusLengthRequired, "MissingContentLength", "You must provide the Content-Length HTTP header."}
	errTooLarge       = apiError{http.StatusBadRequest, "EntityTooLarge", "Your proposed upload exceeds the maximum allowed object size."}
	errIncompleteBody = apiError{http.StatusBadRequest, "IncompleteBody", "You did not provide the number of bytes specified by the Content-Length HTTP header."}
	errInvalidDigest  = apiError{http.StatusBadRequest, "InvalidDigest", "The Content-MD5 you specified is not valid."}
	errBadDigest      = apiError{http.StatusBadRequest, "BadDigest", "The Content-MD5 you specified did not match what we received."}
	errKeyPattern     = apiError{http.StatusBadRequest, "InvalidArgument", "The object key does not match the key pattern of this bucket."}
	errPrecondition   = apiError{http.StatusPreconditionFailed, "PreconditionFailed", "An object with this key already exists with different content; overwrite is not allowed."}
	errInvalidRange   = apiError{http.StatusRequestedRangeNotSatisfiable, "InvalidRange", "The requested range is not satisfiable"}
	errSlowDown       = apiError{http.StatusServiceUnavailable, "SlowDown", "Please reduce your request rate."}
	errInternal       = apiError{http.StatusInternalServerError, "InternalError", "We encountered an internal error. Please try again."}
	errMethodNotAllow = apiError{http.StatusMethodNotAllowed, "MethodNotAllowed", "The specified method is not allowed against this resource."}
	errServiceUnavail = apiError{http.StatusServiceUnavailable, "ServiceUnavailable", "Service is unable to handle request."}
)

type xmlError struct {
	XMLName   xml.Name `xml:"Error"`
	Code      string   `xml:"Code"`
	Message   string   `xml:"Message"`
	Resource  string   `xml:"Resource,omitempty"`
	RequestID string   `xml:"RequestId"`
}

func writeError(w http.ResponseWriter, r *http.Request, reqID string, e apiError) {
	if e.Status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "1")
	}
	if r.Method == http.MethodHead { // HEAD khong co body
		w.WriteHeader(e.Status)
		return
	}
	body, _ := xml.Marshal(xmlError{Code: e.Code, Message: e.Message, Resource: r.URL.Path, RequestID: reqID})
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("Content-Length", strconv.Itoa(len(xml.Header)+len(body)))
	w.WriteHeader(e.Status)
	w.Write([]byte(xml.Header))
	w.Write(body)
}
