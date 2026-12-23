package llmclient

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/tyemirov/llm-proxy/pkg/llmproxyclient"
)

const (
	connectionSessionRequiredMessage = "llm connection session is required"
	unresponsiveConnectionNotice     = "LLM connection %s did not respond. Gix now tries %s first.\n"
	urlParseOperation                = "parse"
	redactedCredential               = "[REDACTED]"
)

// ConnectionSession records the connections that did not respond during one command run.
// All clients of a run share one session.
type ConnectionSession struct {
	mutex             sync.Mutex
	noticeWriter      io.Writer
	unresponsiveNames []string
	reportedNames     []string
}

// NewConnectionSession starts a run in priority order and sends connection notices to noticeWriter.
func NewConnectionSession(noticeWriter io.Writer) *ConnectionSession {
	return &ConnectionSession{noticeWriter: noticeWriter}
}

// order returns the candidates with unresponsive connections last.
func (session *ConnectionSession) order(candidates []prioritizedClientCandidate) []prioritizedClientCandidate {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	return session.orderLocked(candidates)
}

func (session *ConnectionSession) orderLocked(candidates []prioritizedClientCandidate) []prioritizedClientCandidate {
	orderedCandidates := slices.Clone(candidates)
	slices.SortStableFunc(orderedCandidates, func(first, second prioritizedClientCandidate) int {
		return slices.Index(session.unresponsiveNames, first.name) - slices.Index(session.unresponsiveNames, second.name)
	})
	return orderedCandidates
}

func (session *ConnectionSession) recordResponse(connectionName string) {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	session.removeUnresponsiveLocked(connectionName)
}

// recordNoResponse moves a connection behind the others. It reports the first such move of each connection.
func (session *ConnectionSession) recordNoResponse(connectionName string, candidates []prioritizedClientCandidate) error {
	session.mutex.Lock()
	defer session.mutex.Unlock()
	previousFirstName := session.orderLocked(candidates)[0].name
	session.removeUnresponsiveLocked(connectionName)
	session.unresponsiveNames = append(session.unresponsiveNames, connectionName)
	currentFirstName := session.orderLocked(candidates)[0].name
	if currentFirstName == previousFirstName || slices.Contains(session.reportedNames, connectionName) {
		return nil
	}
	session.reportedNames = append(session.reportedNames, connectionName)
	if _, noticeError := fmt.Fprintf(session.noticeWriter, unresponsiveConnectionNotice, connectionName, currentFirstName); noticeError != nil {
		return fmt.Errorf("report unresponsive llm connection %s: %w", connectionName, noticeError)
	}
	return nil
}

func (session *ConnectionSession) removeUnresponsiveLocked(connectionName string) {
	session.unresponsiveNames = slices.DeleteFunc(session.unresponsiveNames, func(unresponsiveName string) bool {
		return unresponsiveName == connectionName
	})
}

// connectionDidNotRespond reports whether a request ended without a complete response from the provider.
func connectionDidNotRespond(requestError error) bool {
	var proxyFailure *llmproxyclient.HTTPFailure
	if errors.As(requestError, &proxyFailure) {
		return proxyFailure.StatusCode() == http.StatusGatewayTimeout
	}
	// The proxy client formats transport errors as text, so only its sentinel identifies them.
	if errors.Is(requestError, llmproxyclient.ErrClientHTTPFailure) || errors.Is(requestError, io.ErrUnexpectedEOF) {
		return true
	}
	var addressError *url.Error
	if errors.As(requestError, &addressError) && addressError.Op == urlParseOperation {
		return false
	}
	var networkError net.Error
	return errors.As(requestError, &networkError)
}

// credentialSafeHTTPClient removes the credential from transport errors before the proxy client formats them.
type credentialSafeHTTPClient struct {
	client     llmproxyclient.HTTPDoer
	credential string
}

func (client credentialSafeHTTPClient) Do(request *http.Request) (*http.Response, error) {
	response, requestError := client.client.Do(request)
	if requestError == nil {
		return response, nil
	}
	var addressError *url.Error
	if errors.As(requestError, &addressError) {
		endpoint := url.URL{Scheme: request.URL.Scheme, Host: request.URL.Host, Path: request.URL.Path}
		requestError = &url.Error{Op: addressError.Op, URL: endpoint.String(), Err: addressError.Err}
	}
	// A redirect error can repeat the request query in its own text.
	errorText := requestError.Error()
	safeText := strings.NewReplacer(client.credential, redactedCredential, url.QueryEscape(client.credential), redactedCredential).Replace(errorText)
	if safeText != errorText {
		return response, errors.New(safeText)
	}
	return response, requestError
}
