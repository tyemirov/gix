package web

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	indexRoutePathConstant               = "/"
	assetsRoutePathConstant              = "/assets"
	apiRepositoryScopeRoutePathConstant  = "/api/scope"
	apiRepositoriesRoutePathConstant     = "/api/repos"
	apiFoldersRoutePathConstant          = "/api/folders"
	apiAuditInspectRoutePathConstant     = "/api/audit/inspections"
	apiOperationsRoutePathConstant       = "/api/operations"
	indexDocumentFilePathConstant        = "ui/index.html"
	htmlContentTypeConstant              = "text/html; charset=utf-8"
	serverShutdownTimeoutConstant        = 5 * time.Second
	maximumResourceRequestBytes          = 1 << 20
	missingServerAddressErrorConstant    = "missing server address"
	missingScopeLoaderErrorConstant      = "missing repository scope loader"
	missingCatalogLoaderErrorConstant    = "missing repository catalog loader"
	missingDirectoryBrowserErrorConstant = "missing directory browser"
	missingAuditInspectorErrorConstant   = "missing audit inspector"
	missingAuditChangeExecutorConstant   = "missing audit change executor"
	missingFolderPathErrorConstant       = "missing folder path"
	invalidAuditOperationCodeConstant    = "invalid_operation"
)

//go:embed ui ui/assets/third_party/wunderbaum/wunderbaum.esm.min.js ui/assets/third_party/wunderbaum/wunderbaum.css
var embeddedUIFiles embed.FS

type serverRuntimeOptions struct {
	address          string
	loadScope        func(context.Context) (RepositoryScope, error)
	loadRepositories func(context.Context) RepositoryCatalog
	browseDirs       DirectoryBrowser
	inspectAudit     AuditInspector
	applyAudit       AuditChangeExecutor
	authorizeAudit   AuditPathAuthorizer
	planOperation    func(context.Context, OperationPlanRequest) ([]OperationPlanTarget, error)
	inspectCheckout  func(context.Context, string) (CheckoutDetails, error)
	onListening      func(net.Addr) error
}

// Server hosts the embedded gix browser interface and JSON API.
type Server struct {
	engine          *gin.Engine
	httpServer      *http.Server
	options         serverRuntimeOptions
	indexHTML       []byte
	operations      *operationService
	catalogSlot     chan struct{}
	requestSequence atomic.Uint64
}

// Run starts the configured server and blocks until the context is canceled or the server exits.
func Run(executionContext context.Context, options ServerOptions) error {
	server, serverError := NewServer(options)
	if serverError != nil {
		return serverError
	}

	return server.ListenAndServeContext(executionContext)
}

// NewServer assembles a reusable HTTP server instance.
func NewServer(options ServerOptions) (*Server, error) {
	runtimeOptions, optionsError := newServerRuntimeOptions(options)
	if optionsError != nil {
		return nil, optionsError
	}

	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.Use(func(requestContext *gin.Context) {
		requestContext.Header("Cache-Control", "no-store")
		requestContext.Next()
	})

	indexHTML, indexHTMLError := embeddedFile(indexDocumentFilePathConstant)
	if indexHTMLError != nil {
		return nil, indexHTMLError
	}
	assetsFileSystem, assetsFileSystemError := embeddedFileSystem("ui/assets")
	if assetsFileSystemError != nil {
		return nil, assetsFileSystemError
	}

	server := &Server{
		engine:      engine,
		options:     runtimeOptions,
		indexHTML:   indexHTML,
		operations:  newOperationService(runtimeOptions.applyAudit, runtimeOptions.authorizeAudit, time.Now),
		catalogSlot: make(chan struct{}, 1),
	}
	server.httpServer = &http.Server{
		Addr:    runtimeOptions.address,
		Handler: engine,
	}
	server.registerRoutes(assetsFileSystem)

	return server, nil
}

// Handler exposes the HTTP handler for tests and custom hosting.
func (server *Server) Handler() http.Handler {
	return server.engine
}

// Serve accepts an existing listener.
func (server *Server) Serve(listener net.Listener) error {
	return server.httpServer.Serve(listener)
}

// ListenAndServeContext starts the server on the configured address and shuts it down when the context is canceled.
func (server *Server) ListenAndServeContext(executionContext context.Context) error {
	listener, listenError := net.Listen("tcp", server.httpServer.Addr)
	if listenError != nil {
		return fmt.Errorf("bind web listener %s: %w", server.httpServer.Addr, listenError)
	}
	if announce := server.options.onListening; announce != nil {
		if err := announce(listener.Addr()); err != nil {
			announcementError := fmt.Errorf("announce web listener %s: %w", listener.Addr(), err)
			return errors.Join(announcementError, listener.Close())
		}
	}
	return server.serveContext(executionContext, listener)
}

func (server *Server) serveContext(executionContext context.Context, listener net.Listener) error {
	if executionContext == nil {
		executionContext = context.Background()
	}
	server.httpServer.BaseContext = func(net.Listener) context.Context {
		return executionContext
	}
	serverErrorChannel := make(chan error, 1)
	go func() {
		serveError := server.Serve(listener)
		if errors.Is(serveError, http.ErrServerClosed) {
			serverErrorChannel <- nil
			return
		}
		serverErrorChannel <- serveError
	}()

	select {
	case serveError := <-serverErrorChannel:
		return serveError
	case <-executionContext.Done():
		shutdownContext, cancelShutdown := context.WithTimeout(context.Background(), serverShutdownTimeoutConstant)
		defer cancelShutdown()

		shutdownError := server.httpServer.Shutdown(shutdownContext)
		serveError := <-serverErrorChannel
		if shutdownError != nil {
			return shutdownError
		}
		return serveError
	}
}

func newServerRuntimeOptions(options ServerOptions) (serverRuntimeOptions, error) {
	trimmedAddress := strings.TrimSpace(options.Address)
	if len(trimmedAddress) == 0 {
		return serverRuntimeOptions{}, errors.New(missingServerAddressErrorConstant)
	}
	if options.LoadRepositories == nil {
		return serverRuntimeOptions{}, errors.New(missingCatalogLoaderErrorConstant)
	}
	if options.LoadRepositoryScope == nil {
		return serverRuntimeOptions{}, errors.New(missingScopeLoaderErrorConstant)
	}
	if options.BrowseDirectories == nil {
		return serverRuntimeOptions{}, errors.New(missingDirectoryBrowserErrorConstant)
	}
	if options.InspectAudit == nil {
		return serverRuntimeOptions{}, errors.New(missingAuditInspectorErrorConstant)
	}
	if options.ApplyAuditChanges == nil {
		return serverRuntimeOptions{}, errors.New(missingAuditChangeExecutorConstant)
	}

	return serverRuntimeOptions{
		address:          trimmedAddress,
		loadScope:        options.LoadRepositoryScope,
		loadRepositories: options.LoadRepositories,
		browseDirs:       options.BrowseDirectories,
		inspectAudit:     options.InspectAudit,
		applyAudit:       options.ApplyAuditChanges,
		authorizeAudit:   options.AuthorizeAuditPaths,
		planOperation:    options.PlanOperation,
		inspectCheckout:  options.InspectCheckout,
		onListening:      options.OnListening,
	}, nil
}

func embeddedFileSystem(subdirectory string) (http.FileSystem, error) {
	subtree, subtreeError := fs.Sub(embeddedUIFiles, subdirectory)
	if subtreeError != nil {
		return nil, subtreeError
	}
	return http.FS(subtree), nil
}

func embeddedFile(path string) ([]byte, error) {
	return embeddedUIFiles.ReadFile(path)
}

func (server *Server) registerRoutes(assetsFileSystem http.FileSystem) {
	server.engine.GET(indexRoutePathConstant, func(requestContext *gin.Context) {
		requestContext.Data(http.StatusOK, htmlContentTypeConstant, server.indexHTML)
	})
	server.engine.StaticFS(assetsRoutePathConstant, assetsFileSystem)
	server.engine.GET(apiRepositoryScopeRoutePathConstant, server.handleRepositoryScope)
	server.engine.GET(apiRepositoriesRoutePathConstant, server.handleRepositories)
	server.engine.GET(apiFoldersRoutePathConstant, server.handleBrowseDirectories)
	server.engine.POST(apiAuditInspectRoutePathConstant, server.handleInspectAudit)
	server.engine.GET(apiCheckoutsRoute, server.handleCheckoutDetails)
	server.engine.GET(apiOperationTypesRoute, server.handleOperationTypes)
	server.engine.POST(apiOperationPlansRoute, server.handleCreateOperationPlan)
	server.engine.GET(apiOperationPlansRoute+"/:plan_id", server.handleReadOperationPlan)
	server.engine.POST(apiOperationsRoutePathConstant, server.handleApplyOperation)
	server.engine.GET(apiOperationsRoutePathConstant+"/:operation_id", server.handleReadOperation)
}

func (server *Server) handleRepositoryScope(requestContext *gin.Context) {
	scope, err := server.options.loadScope(requestContext.Request.Context())
	if err != nil {
		server.writeError(requestContext, http.StatusInternalServerError, "scope_unavailable", err.Error())
		return
	}
	requestContext.JSON(http.StatusOK, scope)
}

func (server *Server) handleRepositories(requestContext *gin.Context) {
	catalog, err := server.loadCatalog(requestContext.Request.Context())
	if err != nil {
		server.writeError(requestContext, http.StatusServiceUnavailable, "catalog_unavailable", err.Error())
		return
	}
	requestContext.JSON(http.StatusOK, catalog)
}

func (server *Server) loadCatalog(executionContext context.Context) (RepositoryCatalog, error) {
	select {
	case <-executionContext.Done():
		return RepositoryCatalog{}, executionContext.Err()
	case server.catalogSlot <- struct{}{}:
	}
	defer func() { <-server.catalogSlot }()

	if err := executionContext.Err(); err != nil {
		return RepositoryCatalog{}, err
	}
	catalog := server.options.loadRepositories(executionContext)
	return catalog, executionContext.Err()
}

func (server *Server) handleBrowseDirectories(requestContext *gin.Context) {
	folderPath := requestContext.Query("path")
	if len(folderPath) == 0 {
		server.writeError(requestContext, http.StatusBadRequest, "missing_folder_path", missingFolderPathErrorConstant)
		return
	}

	response := server.options.browseDirs(requestContext.Request.Context(), folderPath)
	if response.Error != "" {
		server.writeError(requestContext, http.StatusInternalServerError, "directory_unavailable", response.Error)
		return
	}
	requestContext.JSON(http.StatusOK, response)
}

func (server *Server) handleInspectAudit(requestContext *gin.Context) {
	var request AuditInspectionRequest
	if err := decodeResourceRequest(requestContext, &request); err != nil {
		server.writeRequestError(requestContext, "invalid_inspection", err)
		return
	}
	if request.Exact {
		if request.IncludeAll {
			server.writeError(requestContext, http.StatusUnprocessableEntity, "invalid_inspection", "including non-Git folders requires a folder scope")
			return
		}
		if err := validateTargetPaths(request.Roots); err != nil {
			server.writeError(requestContext, http.StatusUnprocessableEntity, "invalid_inspection", err.Error())
			return
		}
	}
	ctx := requestContext.Request.Context()
	if authorize := server.options.authorizeAudit; authorize != nil {
		targets, err := resolveAuditInspectionTargets(ctx, request.Roots)
		if err == nil {
			err = authorize(ctx, targets)
		}
		if err != nil {
			server.writeCheckoutError(requestContext, "audit_scope_rejected", err)
			return
		}
	}
	response := server.options.inspectAudit(ctx, request)
	if response.Error != "" {
		server.writeError(requestContext, http.StatusInternalServerError, "inspection_failed", response.Error)
		return
	}
	requestContext.JSON(http.StatusOK, response)
}

func (server *Server) handleApplyOperation(requestContext *gin.Context) {
	key := strings.TrimSpace(requestContext.GetHeader("Idempotency-Key"))
	if key == "" {
		server.writeError(requestContext, http.StatusUnprocessableEntity, "missing_idempotency_key", "Idempotency-Key is required")
		return
	}
	var request operationSubmission
	if err := decodeResourceRequest(requestContext, &request); err != nil {
		server.writeRequestError(requestContext, invalidAuditOperationCodeConstant, err)
		return
	}
	if request.PlanID == "" {
		normalized, err := normalizeAuditChangeRequest(request.AuditChangeApplyRequest)
		if err != nil {
			server.writeError(requestContext, http.StatusUnprocessableEntity, invalidAuditOperationCodeConstant, err.Error())
			return
		}
		request.AuditChangeApplyRequest = normalized
	} else if request.Changes != nil {
		server.writeError(requestContext, http.StatusUnprocessableEntity, invalidAuditOperationCodeConstant, "submit a reviewed plan or queued audit changes")
		return
	}
	response, status, operationError := server.operations.apply(requestContext.Request.Context(), key, request)
	if operationError != nil {
		code := "operation_rejected"
		if status == http.StatusUnprocessableEntity {
			code = invalidAuditOperationCodeConstant
		}
		server.writeError(requestContext, status, code, operationError.Error())
		return
	}
	requestContext.Header("Location", apiOperationsRoutePathConstant+"/"+response.OperationID)
	requestContext.JSON(status, response)
}

func (server *Server) handleReadOperation(requestContext *gin.Context) {
	response, exists := server.operations.read(requestContext.Param("operation_id"))
	if !exists {
		server.writeError(requestContext, http.StatusNotFound, "operation_missing", "operation does not exist in this server session")
		return
	}
	requestContext.JSON(http.StatusOK, response)
}

func (server *Server) writeError(requestContext *gin.Context, status int, code, message string) {
	requestContext.JSON(status, APIError{
		Code: code, Message: message, RequestID: fmt.Sprintf("request-%016x", server.requestSequence.Add(1)),
	})
}

func (server *Server) writeRequestError(requestContext *gin.Context, code string, err error) {
	status := http.StatusUnprocessableEntity
	var sizeError *http.MaxBytesError
	if errors.As(err, &sizeError) {
		status, code = http.StatusRequestEntityTooLarge, "request_too_large"
	}
	server.writeError(requestContext, status, code, err.Error())
}

func decodeResourceRequest(requestContext *gin.Context, destination any) error {
	mediaType, _, err := mime.ParseMediaType(requestContext.GetHeader("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return errors.New("Content-Type must be application/json")
	}
	requestContext.Request.Body = http.MaxBytesReader(requestContext.Writer, requestContext.Request.Body, maximumResourceRequestBytes)
	decoder := json.NewDecoder(requestContext.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return fmt.Errorf("decode request: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("request must contain exactly one JSON value")
	}
	return nil
}
