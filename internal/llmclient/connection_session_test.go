package llmclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/utils/llm"
)

const (
	unresponsiveConnectionTimeout = 50 * time.Millisecond
	proxyCredentialFixture        = "proxy-credential-fixture"
	openAIResponseFixture         = `{"choices":[{"message":{"role":"assistant","content":"from openai"}}]}`
	proxyFirstNotice              = "LLM connection llm_proxy did not respond. Gix now tries openai first.\n"
)

type connectionFixture struct {
	requestCount atomic.Int32
	server       *httptest.Server
}

func newConnectionFixture(testInstance *testing.T, handler http.HandlerFunc) *connectionFixture {
	testInstance.Helper()
	fixture := &connectionFixture{}
	fixture.server = httptest.NewServer(http.HandlerFunc(func(responseWriter http.ResponseWriter, request *http.Request) {
		fixture.requestCount.Add(1)
		handler(responseWriter, request)
	}))
	testInstance.Cleanup(fixture.server.Close)
	return fixture
}

func holdRequestUntilClientLeaves(_ http.ResponseWriter, request *http.Request) {
	_, _ = io.Copy(io.Discard, request.Body)
	<-request.Context().Done()
}

func respondWith(body string) http.HandlerFunc {
	return func(responseWriter http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(responseWriter, body)
	}
}

func rejectWith(status int) http.HandlerFunc {
	return func(responseWriter http.ResponseWriter, _ *http.Request) {
		responseWriter.WriteHeader(status)
	}
}

func proxyFirstProfiles(proxyURL string, openAIURL string) ConnectionProfiles {
	return ConnectionProfiles{
		OpenAI:   OpenAIConnectionProfile{Priority: 2, BaseURL: openAIURL, Credential: "openai-credential-fixture", Model: "gpt-5.6-terra"},
		LLMProxy: LLMProxyConnectionProfile{Priority: 1, BaseURL: proxyURL, Credential: proxyCredentialFixture, Provider: "meta"},
	}
}

func newSessionClient(testInstance *testing.T, profiles ConnectionProfiles, session *ConnectionSession) llm.ChatClient {
	testInstance.Helper()
	client, clientError := NewPrioritizedFactory(profiles, LLMProxySelection{}, RuntimeConfig{
		HTTPClient:     &http.Client{Timeout: unresponsiveConnectionTimeout},
		RequestTimeout: time.Minute,
		RetryAttempts:  1,
		Session:        session,
	}, nil)
	require.NoError(testInstance, clientError)
	return client
}

func chatRequestFixture() llm.ChatRequest {
	return llm.ChatRequest{Messages: []llm.Message{{Role: "user", Content: "summarize"}}}
}

func TestConnectionSessionTriesUnresponsiveConnectionOncePerRun(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	profiles := proxyFirstProfiles(proxy.server.URL, openAI.server.URL)
	var notices bytes.Buffer
	session := NewConnectionSession(&notices)

	// Sync builds separate clients in one run, and they share one session.
	for range 2 {
		client := newSessionClient(testInstance, profiles, session)
		for range 2 {
			response, responseError := client.Chat(context.Background(), chatRequestFixture())
			require.NoError(testInstance, responseError)
			require.Equal(testInstance, "from openai", response)
		}
	}

	require.Equal(testInstance, int32(1), proxy.requestCount.Load())
	require.Equal(testInstance, int32(4), openAI.requestCount.Load())
	require.Equal(testInstance, proxyFirstNotice, notices.String())
}

func TestConnectionSessionStartsEachRunInPriorityOrder(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	profiles := proxyFirstProfiles(proxy.server.URL, openAI.server.URL)

	for range 2 {
		client := newSessionClient(testInstance, profiles, NewConnectionSession(io.Discard))
		_, responseError := client.Chat(context.Background(), chatRequestFixture())
		require.NoError(testInstance, responseError)
	}

	require.Equal(testInstance, int32(2), proxy.requestCount.Load())
}

func TestConnectionSessionTreatsRefusedConnectionAsUnresponsive(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, respondWith("unused"))
	proxy.server.Close()
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	var notices bytes.Buffer
	client := newSessionClient(testInstance, proxyFirstProfiles(proxy.server.URL, openAI.server.URL), NewConnectionSession(&notices))

	response, responseError := client.Chat(context.Background(), chatRequestFixture())

	require.NoError(testInstance, responseError)
	require.Equal(testInstance, "from openai", response)
	require.Equal(testInstance, proxyFirstNotice, notices.String())
}

func TestConnectionSessionKeepsPriorityAfterHTTPFailure(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, rejectWith(http.StatusServiceUnavailable))
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	var notices bytes.Buffer
	client := newSessionClient(testInstance, proxyFirstProfiles(proxy.server.URL, openAI.server.URL), NewConnectionSession(&notices))

	for range 2 {
		_, responseError := client.Chat(context.Background(), chatRequestFixture())
		require.NoError(testInstance, responseError)
	}

	require.Equal(testInstance, int32(2), proxy.requestCount.Load())
	require.Empty(testInstance, notices.String())
}

func TestConnectionSessionMovesUnresponsiveOpenAIBehindProxy(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, respondWith("from proxy"))
	openAI := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	profiles := proxyFirstProfiles(proxy.server.URL, openAI.server.URL)
	profiles.OpenAI.Priority, profiles.LLMProxy.Priority = 1, 2
	var notices bytes.Buffer
	client := newSessionClient(testInstance, profiles, NewConnectionSession(&notices))

	for range 2 {
		response, responseError := client.Chat(context.Background(), chatRequestFixture())
		require.NoError(testInstance, responseError)
		require.Equal(testInstance, "from proxy", response)
	}

	require.Equal(testInstance, int32(1), openAI.requestCount.Load())
	require.Equal(testInstance, "LLM connection openai did not respond. Gix now tries llm_proxy first.\n", notices.String())
}

func TestConnectionSessionRetriesUnresponsiveConnectionLastAndRestoresItsPriority(testInstance *testing.T) {
	var proxyResponds, openAIRejects atomic.Bool
	proxy := newConnectionFixture(testInstance, func(responseWriter http.ResponseWriter, request *http.Request) {
		if !proxyResponds.Load() {
			holdRequestUntilClientLeaves(responseWriter, request)
			return
		}
		_, _ = io.WriteString(responseWriter, "from proxy")
	})
	openAI := newConnectionFixture(testInstance, func(responseWriter http.ResponseWriter, _ *http.Request) {
		if openAIRejects.Load() {
			responseWriter.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(responseWriter, openAIResponseFixture)
	})
	client := newSessionClient(testInstance, proxyFirstProfiles(proxy.server.URL, openAI.server.URL), NewConnectionSession(io.Discard))
	_, firstError := client.Chat(context.Background(), chatRequestFixture())
	require.NoError(testInstance, firstError)

	proxyResponds.Store(true)
	openAIRejects.Store(true)
	recovered, recoveredError := client.Chat(context.Background(), chatRequestFixture())
	require.NoError(testInstance, recoveredError)
	require.Equal(testInstance, "from proxy", recovered)
	require.Equal(testInstance, int32(2), openAI.requestCount.Load())

	restored, restoredError := client.Chat(context.Background(), chatRequestFixture())
	require.NoError(testInstance, restoredError)
	require.Equal(testInstance, "from proxy", restored)
	require.Equal(testInstance, int32(2), openAI.requestCount.Load(), "the responsive proxy regains its priority")
}

func TestConnectionSessionIgnoresCallerCancellation(testInstance *testing.T) {
	requestStarted := make(chan struct{}, 1)
	proxy := newConnectionFixture(testInstance, func(responseWriter http.ResponseWriter, request *http.Request) {
		requestStarted <- struct{}{}
		holdRequestUntilClientLeaves(responseWriter, request)
	})
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	var notices bytes.Buffer
	client, clientError := NewPrioritizedFactory(proxyFirstProfiles(proxy.server.URL, openAI.server.URL), LLMProxySelection{}, RuntimeConfig{
		RequestTimeout: time.Minute,
		RetryAttempts:  1,
		Session:        NewConnectionSession(&notices),
	}, nil)
	require.NoError(testInstance, clientError)
	callerContext, cancelCaller := context.WithCancel(context.Background())
	go func() {
		<-requestStarted
		cancelCaller()
	}()

	_, responseError := client.Chat(callerContext, chatRequestFixture())

	require.ErrorContains(testInstance, responseError, "llm connection attempt cancelled")
	require.Empty(testInstance, notices.String())
	require.Zero(testInstance, openAI.requestCount.Load())
}

func TestConnectionSessionSharesStateBetweenConcurrentRequests(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	openAI := newConnectionFixture(testInstance, respondWith(openAIResponseFixture))
	var notices bytes.Buffer
	client := newSessionClient(testInstance, proxyFirstProfiles(proxy.server.URL, openAI.server.URL), NewConnectionSession(&notices))

	var requests sync.WaitGroup
	responseErrors := make(chan error, 4)
	for range cap(responseErrors) {
		requests.Go(func() {
			_, responseError := client.Chat(context.Background(), chatRequestFixture())
			responseErrors <- responseError
		})
	}
	requests.Wait()
	close(responseErrors)
	for responseError := range responseErrors {
		require.NoError(testInstance, responseError)
	}
	require.Equal(testInstance, proxyFirstNotice, notices.String())
}

func TestConnectionSessionReportsEachConnectionOnceWhenNoneRespond(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	openAI := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	var notices bytes.Buffer
	client := newSessionClient(testInstance, proxyFirstProfiles(proxy.server.URL, openAI.server.URL), NewConnectionSession(&notices))

	for range 2 {
		_, responseError := client.Chat(context.Background(), chatRequestFixture())
		require.ErrorContains(testInstance, responseError, "all llm connections failed")
	}

	require.Equal(testInstance, proxyFirstNotice+"LLM connection openai did not respond. Gix now tries llm_proxy first.\n", notices.String())
}

func TestConnectionSessionKeepsSilentWithOneConnection(testInstance *testing.T) {
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	profiles := proxyFirstProfiles(proxy.server.URL, "https://api.openai.example")
	profiles.OpenAI.Credential = ""
	var notices bytes.Buffer
	client := newSessionClient(testInstance, profiles, NewConnectionSession(&notices))

	_, responseError := client.Chat(context.Background(), chatRequestFixture())

	require.ErrorContains(testInstance, responseError, "all llm connections failed: llm_proxy: ")
	require.Empty(testInstance, notices.String())
}

type failingNoticeWriter struct{}

func (failingNoticeWriter) Write([]byte) (int, error) {
	return 0, errors.New("notice stream closed")
}

func TestConnectionSessionKeepsResponseAfterNoticeFailure(testInstance *testing.T) {
	var openAIRejects atomic.Bool
	proxy := newConnectionFixture(testInstance, holdRequestUntilClientLeaves)
	openAI := newConnectionFixture(testInstance, func(responseWriter http.ResponseWriter, _ *http.Request) {
		if openAIRejects.Load() {
			responseWriter.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(responseWriter, openAIResponseFixture)
	})
	profiles := proxyFirstProfiles(proxy.server.URL, openAI.server.URL)

	response, responseError := newSessionClient(testInstance, profiles, NewConnectionSession(failingNoticeWriter{})).Chat(context.Background(), chatRequestFixture())
	require.NoError(testInstance, responseError)
	require.Equal(testInstance, "from openai", response)

	openAIRejects.Store(true)
	_, responseError = newSessionClient(testInstance, profiles, NewConnectionSession(failingNoticeWriter{})).Chat(context.Background(), chatRequestFixture())
	require.ErrorContains(testInstance, responseError, "report unresponsive llm connection llm_proxy: notice stream closed")
}

func truncateResponse(responseWriter http.ResponseWriter, _ *http.Request) {
	responseWriter.Header().Set("Content-Length", "1000")
	_, _ = io.WriteString(responseWriter, "{")
}

func TestConnectionDidNotRespondClassifiesProviderFailures(testInstance *testing.T) {
	testCases := []struct {
		name         string
		handler      http.HandlerFunc
		unresponsive bool
	}{
		{name: "timeout", handler: holdRequestUntilClientLeaves, unresponsive: true},
		{name: "truncated response", handler: truncateResponse, unresponsive: true},
		{name: "authentication failure", handler: rejectWith(http.StatusUnauthorized)},
		{name: "service unavailable", handler: rejectWith(http.StatusServiceUnavailable)},
	}
	for _, testCase := range testCases {
		for _, connectionName := range []string{connectionLLMProxy, FallbackProvider} {
			testInstance.Run(connectionName+" "+testCase.name, func(testInstance *testing.T) {
				server := newConnectionFixture(testInstance, testCase.handler).server
				require.Equal(testInstance, testCase.unresponsive, connectionDidNotRespond(singleConnectionFailure(testInstance, connectionName, server.URL)))
			})
		}
	}

	testInstance.Run("llm_proxy gateway timeout", func(testInstance *testing.T) {
		server := newConnectionFixture(testInstance, rejectWith(http.StatusGatewayTimeout)).server
		require.True(testInstance, connectionDidNotRespond(singleConnectionFailure(testInstance, connectionLLMProxy, server.URL)))
	})
	testInstance.Run("openai malformed address", func(testInstance *testing.T) {
		require.False(testInstance, connectionDidNotRespond(singleConnectionFailure(testInstance, FallbackProvider, "http://[malformed")))
	})
}

func singleConnectionFailure(testInstance *testing.T, connectionName string, baseURL string) error {
	testInstance.Helper()
	configuration := Config{
		Transport: TransportOpenAICompatible, Provider: FallbackProvider, Model: "gpt-5.6-terra",
		BaseURL: baseURL, APIKey: "credential-fixture", RetryAttempts: 1,
		HTTPClient: &http.Client{Timeout: unresponsiveConnectionTimeout}, RequestTimeout: time.Minute,
	}
	if connectionName == connectionLLMProxy {
		configuration.Transport, configuration.Provider = TransportLLMProxy, "meta"
	}
	client, clientError := NewFactory(configuration)
	require.NoError(testInstance, clientError)
	_, requestError := client.Chat(context.Background(), chatRequestFixture())
	require.Error(testInstance, requestError)
	return requestError
}

func TestNewPrioritizedFactoryRequiresConnectionSession(testInstance *testing.T) {
	_, clientError := NewPrioritizedFactory(proxyFirstProfiles("https://llm-proxy.example", "https://api.openai.example"), LLMProxySelection{}, RuntimeConfig{}, nil)

	require.EqualError(testInstance, clientError, connectionSessionRequiredMessage)
}

func TestProxyTransportFailureOmitsCredential(testInstance *testing.T) {
	testCases := []struct {
		name    string
		handler http.HandlerFunc
		closed  bool
	}{
		{name: "timeout", handler: holdRequestUntilClientLeaves},
		{name: "refused", handler: respondWith("unused"), closed: true},
		{name: "redirect loop", handler: func(responseWriter http.ResponseWriter, request *http.Request) {
			http.Redirect(responseWriter, request, request.URL.String(), http.StatusTemporaryRedirect)
		}},
		{name: "malformed redirect", handler: func(responseWriter http.ResponseWriter, request *http.Request) {
			responseWriter.Header().Set("Location", "http://[malformed?"+request.URL.RawQuery)
			responseWriter.WriteHeader(http.StatusTemporaryRedirect)
		}},
	}
	for _, testCase := range testCases {
		testInstance.Run(testCase.name, func(testInstance *testing.T) {
			proxy := newConnectionFixture(testInstance, testCase.handler)
			if testCase.closed {
				proxy.server.Close()
			}
			profiles := proxyFirstProfiles(proxy.server.URL, "https://api.openai.example")
			profiles.OpenAI.Credential = ""
			client := newSessionClient(testInstance, profiles, NewConnectionSession(io.Discard))

			_, responseError := client.Chat(context.Background(), chatRequestFixture())

			require.ErrorContains(testInstance, responseError, "llm_proxy: ")
			require.NotContains(testInstance, responseError.Error(), proxyCredentialFixture)
		})
	}
}
