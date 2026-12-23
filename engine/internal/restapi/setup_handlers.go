package restapi

import (
	"context"
	"errors"
	"strings"

	"platrium/internal/apperr"
	"platrium/internal/cluster"
	"platrium/internal/setup"
)

// SetupState implements GET /setup.
func (a *RestAPI) SetupState(ctx context.Context, _ SetupStateRequestObject) (SetupStateResponseObject, error) {
	ready, err := a.Setup.Ready(ctx)
	if err != nil {
		return nil, err
	}
	return SetupState200JSONResponse{Ready: ready}, nil
}

// SetupComplete implements POST /setup, which works once.
func (a *RestAPI) SetupComplete(ctx context.Context, request SetupCompleteRequestObject) (SetupCompleteResponseObject, error) {
	if request.Body == nil {
		return SetupComplete400JSONResponse{Message: ptr("missing request body")}, nil
	}
	err := a.Setup.Complete(ctx, setup.Params{
		OrganizationName: request.Body.OrganizationName,
		AdminEmail:       request.Body.Email,
		AdminPassword:    request.Body.Password,
	})
	switch {
	case errors.Is(err, cluster.ErrReady):
		return SetupComplete409JSONResponse{Message: ptr(err.Error())}, nil
	case errors.Is(err, apperr.ErrInvalid):
		return SetupComplete400JSONResponse{Message: ptr(strings.TrimPrefix(err.Error(), apperr.ErrInvalid.Error()+": "))}, nil
	case err != nil:
		return nil, err
	}
	return SetupComplete204Response{}, nil
}
