package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/tyemirov/gix/internal/githubauth"
)

const (
	testListenAddress  = "127.0.0.1:0"
	testServerDeadline = 5 * time.Second
)

func testServerOptions() ServerOptions {
	return ServerOptions{
		Address: testListenAddress,
		LoadRepositoryScope: func(context.Context) (RepositoryScope, error) {
			return RepositoryScope{LaunchPath: "/fleet", ExplorerRoot: "/fleet"}, nil
		},
		LoadRepositories:  func(context.Context) RepositoryCatalog { return RepositoryCatalog{} },
		BrowseDirectories: func(context.Context, string) DirectoryListing { return DirectoryListing{} },
		InspectAudit: func(context.Context, AuditInspectionRequest) AuditInspectionResponse {
			return AuditInspectionResponse{}
		},
		ApplyAuditChanges: func(context.Context, AuditChangeApplyRequest) AuditChangeApplyResponse {
			return AuditChangeApplyResponse{}
		},
	}
}

func TestServeContextPropagatesLaunchContextToRequests(testInstance *testing.T) {
	contextValue := "configured-token"
	executionContext, cancelExecution := context.WithCancel(
		githubauth.WithCredential(context.Background(), contextValue),
	)
	defer cancelExecution()

	requestContextValues := make(chan string, 1)
	options := testServerOptions()
	options.BrowseDirectories = func(requestContext context.Context, folderPath string) DirectoryListing {
		resolvedToken, _ := githubauth.ResolveToken(requestContext, nil)
		requestContextValues <- resolvedToken
		return DirectoryListing{Path: folderPath}
	}
	server, serverError := NewServer(options)
	require.NoError(testInstance, serverError)

	listener, listenError := net.Listen("tcp", testListenAddress)
	require.NoError(testInstance, listenError)

	serverErrors := make(chan error, 1)
	go func() {
		serverErrors <- server.serveContext(executionContext, listener)
	}()

	requestURL := "http://" + listener.Addr().String() + apiFoldersRoutePathConstant + "?path=" + url.QueryEscape("/tmp")
	response, requestError := http.Get(requestURL)
	require.NoError(testInstance, requestError)
	_, readError := io.Copy(io.Discard, response.Body)
	require.NoError(testInstance, readError)
	require.NoError(testInstance, response.Body.Close())
	require.Equal(testInstance, http.StatusOK, response.StatusCode)
	require.Equal(testInstance, contextValue, <-requestContextValues)

	cancelExecution()
	require.NoError(testInstance, <-serverErrors)
}

func TestWebServerServesIndexAndScopeWhileCatalogIsLoading(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client := &http.Client{Timeout: testServerDeadline}
	defer client.CloseIdleConnections()

	listening := make(chan net.Addr, 1)
	loading := make(chan struct{}, 1)
	releaseCatalog := make(chan struct{})
	catalog := RepositoryCatalog{Repositories: []RepositoryDescriptor{{ID: "one", Name: "first", Path: "/fleet/first"}}}
	options := testServerOptions()
	options.OnListening = func(address net.Addr) error {
		listening <- address
		return nil
	}
	options.LoadRepositories = func(requestContext context.Context) RepositoryCatalog {
		loading <- struct{}{}
		select {
		case <-releaseCatalog:
			return catalog
		case <-requestContext.Done():
			return RepositoryCatalog{}
		}
	}

	serverErrors := make(chan error, 1)
	go func() { serverErrors <- Run(ctx, options) }()
	var baseURL string
	select {
	case address := <-listening:
		baseURL = "http://" + address.String()
	case err := <-serverErrors:
		t.Fatalf("server stopped before binding: %v", err)
	case <-time.After(client.Timeout):
		t.Fatal("server did not announce its address")
	}

	type catalogResult struct {
		catalog RepositoryCatalog
		status  int
		err     error
	}
	results := make(chan catalogResult, 1)
	go func() {
		response, err := client.Get(baseURL + apiRepositoriesRoutePathConstant)
		if err != nil {
			results <- catalogResult{err: err}
			return
		}
		defer response.Body.Close()
		var returnedCatalog RepositoryCatalog
		err = json.NewDecoder(response.Body).Decode(&returnedCatalog)
		results <- catalogResult{catalog: returnedCatalog, status: response.StatusCode, err: err}
	}()
	select {
	case <-loading:
	case <-time.After(client.Timeout):
		t.Fatal("catalog request did not reach the loader")
	}

	document, err := client.Get(baseURL + indexRoutePathConstant)
	require.NoError(t, err)
	contents, err := io.ReadAll(document.Body)
	require.NoError(t, err)
	require.NoError(t, document.Body.Close())
	require.Equal(t, http.StatusOK, document.StatusCode)
	scopeResponse, err := client.Get(baseURL + apiRepositoryScopeRoutePathConstant)
	require.NoError(t, err)
	var scope RepositoryScope
	require.NoError(t, json.NewDecoder(scopeResponse.Body).Decode(&scope))
	require.NoError(t, scopeResponse.Body.Close())
	require.Equal(t, http.StatusOK, scopeResponse.StatusCode)
	require.Equal(t, "/fleet", scope.ExplorerRoot)
	require.Contains(t, string(contents), "gix · Repositories")

	close(releaseCatalog)
	result := <-results
	require.NoError(t, result.err)
	require.Equal(t, http.StatusOK, result.status)
	require.Equal(t, catalog, result.catalog)

	cancel()
	require.NoError(t, <-serverErrors)
}

func TestWebServerDoesNotAnnounceOccupiedPort(t *testing.T) {
	listener, err := net.Listen("tcp", testListenAddress)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, listener.Close()) })

	options := testServerOptions()
	options.Address = listener.Addr().String()
	var announced bool
	options.OnListening = func(net.Addr) error {
		announced = true
		return nil
	}

	require.Error(t, Run(t.Context(), options))
	require.False(t, announced)
}

func TestWebServerReleasesListenerAfterAnnouncementFailure(t *testing.T) {
	options := testServerOptions()
	announcementError := errors.New("readiness output failed")
	var boundAddress net.Addr
	options.OnListening = func(address net.Addr) error {
		boundAddress = address
		return announcementError
	}

	require.ErrorIs(t, Run(t.Context(), options), announcementError)
	require.NotNil(t, boundAddress)
	listener, err := net.Listen("tcp", boundAddress.String())
	require.NoError(t, err)
	require.NoError(t, listener.Close())
}

func TestWebServerRequiresCatalogLoader(t *testing.T) {
	options := testServerOptions()
	options.LoadRepositories = nil
	_, err := NewServer(options)
	require.EqualError(t, err, missingCatalogLoaderErrorConstant)
}

type catalogWaitContext struct {
	context.Context
	waitObserved chan<- struct{}
}

func (ctx catalogWaitContext) Done() <-chan struct{} {
	select {
	case ctx.waitObserved <- struct{}{}:
	default:
	}
	return ctx.Context.Done()
}

func TestWebServerCancelsCatalogRequestWaitingForActiveRead(t *testing.T) {
	var calls atomic.Int32
	firstLoading := make(chan struct{})
	firstContext, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	options := testServerOptions()
	options.LoadRepositories = func(ctx context.Context) RepositoryCatalog {
		if calls.Add(1) == 1 {
			close(firstLoading)
			<-ctx.Done()
		}
		return RepositoryCatalog{}
	}
	server, err := NewServer(options)
	require.NoError(t, err)

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		server.Handler().ServeHTTP(
			httptest.NewRecorder(),
			httptest.NewRequestWithContext(firstContext, http.MethodGet, apiRepositoriesRoutePathConstant, nil),
		)
	}()
	select {
	case <-firstLoading:
	case <-time.After(testServerDeadline):
		t.Fatal("first catalog request did not reach the loader")
	}

	secondContext, cancelSecond := context.WithCancel(t.Context())
	defer cancelSecond()
	secondWaiting := make(chan struct{}, 1)
	secondDone := make(chan struct{})
	secondResponse := httptest.NewRecorder()
	go func() {
		defer close(secondDone)
		server.Handler().ServeHTTP(
			secondResponse,
			httptest.NewRequestWithContext(
				catalogWaitContext{Context: secondContext, waitObserved: secondWaiting},
				http.MethodGet,
				apiRepositoriesRoutePathConstant,
				nil,
			),
		)
	}()
	select {
	case <-secondWaiting:
	case <-time.After(testServerDeadline):
		t.Fatal("second request did not wait for the catalog loader")
	}
	cancelSecond()
	select {
	case <-secondDone:
	case <-time.After(testServerDeadline):
		t.Fatal("canceled catalog request blocked behind an active read")
	}
	require.Equal(t, http.StatusServiceUnavailable, secondResponse.Code)
	require.Equal(t, int32(1), calls.Load())

	cancelFirst()
	<-firstDone
	response := httptest.NewRecorder()
	server.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, apiRepositoriesRoutePathConstant, nil))
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, int32(2), calls.Load())
}
