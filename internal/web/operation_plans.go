package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tyemirov/gix/internal/repos/shared"
)

const (
	apiOperationTypesRoute = "/api/operation-types"
	apiOperationPlansRoute = "/api/operation-plans"
	apiCheckoutsRoute      = "/api/checkouts"
	planLifetime           = 30 * time.Minute
	maximumOperationPlans  = 128
)

// ErrTargetOutsideScope indicates that a checkout or folder is outside the launch scope.
var ErrTargetOutsideScope = errors.New("path is outside the workspace roots")

// ErrCheckoutUnavailable indicates that a selected path is no longer a Git worktree root.
var ErrCheckoutUnavailable = errors.New("checkout is unavailable")

var errOperationPlanMissing = errors.New("review this operation again to create a current plan")

type operationPlan struct {
	ID      string                `json:"id"`
	Kind    AuditChangeKind       `json:"kind"`
	Targets []OperationPlanTarget `json:"targets"`
}

type storedOperationPlan struct {
	plan      operationPlan
	createdAt time.Time
	submitted bool
}

type protocolTransition struct {
	From  shared.RemoteProtocol `json:"from"`
	To    shared.RemoteProtocol `json:"to"`
	Label string                `json:"label"`
}

var protocolTransitions = []protocolTransition{
	{From: shared.RemoteProtocolSSH, To: shared.RemoteProtocolHTTPS, Label: "SSH → HTTPS"},
	{From: shared.RemoteProtocolHTTPS, To: shared.RemoteProtocolSSH, Label: "HTTPS → SSH"},
}

type operationType struct {
	Kind                AuditChangeKind      `json:"kind"`
	Label               string               `json:"label"`
	Group               string               `json:"group"`
	ProtocolTransitions []protocolTransition `json:"protocol_transitions"`
}

func supportsProtocolTransition(from, to shared.RemoteProtocol) bool {
	for _, transition := range protocolTransitions {
		if from == transition.From && to == transition.To {
			return true
		}
	}
	return false
}

func validateOperationPlanRequest(request OperationPlanRequest) error {
	if request.Kind != AuditChangeKindConvertProtocol {
		return fmt.Errorf("unsupported operation kind %q", request.Kind)
	}
	if !supportsProtocolTransition(request.SourceProtocol, request.TargetProtocol) {
		return errors.New("select different SSH and HTTPS protocols")
	}
	switch request.TargetKind {
	case OperationTargetCheckouts, OperationTargetFolders:
	default:
		return errors.New("select checkouts or folders for the operation")
	}
	return validateTargetPaths(request.Paths)
}

func validateTargetPaths(paths []string) error {
	if len(paths) == 0 {
		return errors.New("select at least one path")
	}
	for _, path := range paths {
		if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
			return fmt.Errorf("target %q must be an absolute filesystem path", path)
		}
	}
	return nil
}

func (server *Server) handleOperationTypes(requestContext *gin.Context) {
	items := []operationType{}
	if server.options.planOperation != nil {
		items = append(items, operationType{
			Kind: AuditChangeKindConvertProtocol, Label: "Change origin protocol", Group: "Remotes",
			ProtocolTransitions: protocolTransitions,
		})
	}
	requestContext.JSON(http.StatusOK, gin.H{"operations": items})
}

func (server *Server) handleCreateOperationPlan(requestContext *gin.Context) {
	var request OperationPlanRequest
	if err := decodeResourceRequest(requestContext, &request); err != nil {
		server.writeRequestError(requestContext, "invalid_operation_plan", err)
		return
	}
	if err := validateOperationPlanRequest(request); err != nil {
		server.writeError(requestContext, http.StatusUnprocessableEntity, "invalid_operation_plan", err.Error())
		return
	}
	if server.options.planOperation == nil {
		server.writeError(requestContext, http.StatusServiceUnavailable, "planner_unavailable", "repository operation planning is unavailable")
		return
	}
	targets, err := server.options.planOperation(requestContext.Request.Context(), request)
	if err != nil {
		server.writeCheckoutError(requestContext, "operation_plan_failed", err)
		return
	}
	plan := server.operations.storePlan(request.Kind, targets)
	requestContext.Header("Location", apiOperationPlansRoute+"/"+plan.ID)
	requestContext.JSON(http.StatusCreated, plan)
}

func (server *Server) handleReadOperationPlan(requestContext *gin.Context) {
	plan, ok := server.operations.readPlan(requestContext.Param("plan_id"))
	if !ok {
		server.writeError(requestContext, http.StatusNotFound, "operation_plan_missing", errOperationPlanMissing.Error())
		return
	}
	requestContext.JSON(http.StatusOK, plan)
}

func (server *Server) handleCheckoutDetails(requestContext *gin.Context) {
	path := requestContext.Query("path")
	if err := validateTargetPaths([]string{path}); err != nil {
		server.writeError(requestContext, http.StatusUnprocessableEntity, "invalid_checkout", err.Error())
		return
	}
	if server.options.inspectCheckout == nil {
		server.writeError(requestContext, http.StatusServiceUnavailable, "checkout_details_unavailable", "checkout inspection is unavailable")
		return
	}
	details, err := server.options.inspectCheckout(requestContext.Request.Context(), path)
	if err != nil {
		server.writeCheckoutError(requestContext, "checkout_inspection_failed", err)
		return
	}
	requestContext.JSON(http.StatusOK, details)
}

func (server *Server) writeCheckoutError(requestContext *gin.Context, code string, err error) {
	server.writeError(requestContext, checkoutErrorStatus(err), code, err.Error())
}

func checkoutErrorStatus(err error) int {
	switch {
	case errors.Is(err, ErrTargetOutsideScope):
		return http.StatusForbidden
	case errors.Is(err, ErrCheckoutUnavailable):
		return http.StatusNotFound
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusRequestTimeout
	default:
		return http.StatusInternalServerError
	}
}
