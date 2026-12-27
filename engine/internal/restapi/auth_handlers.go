package restapi

import (
	"context"
	"errors"

	"platrium/internal/apperr"
	"platrium/internal/audit"
	"platrium/internal/auth"
	"platrium/internal/auth/actor"
	"platrium/internal/auth/protocol/local"
	"platrium/internal/auth/session"
	"platrium/internal/infra/telemetry"
)

// AuthLocalUserLogin implements the POST /auth/login endpoint
func (a *RestAPI) AuthLocalUserLogin(ctx context.Context, request AuthLocalUserLoginRequestObject) (AuthLocalUserLoginResponseObject, error) {
	res, err := a.localLogin(ctx, request)
	result := "ok"
	if _, refused := res.(AuthLocalUserLogin401JSONResponse); refused {
		result = "refused"
	} else if err != nil {
		result = "error"
	}
	telemetry.SignIns.Add(ctx, 1, "password", result)
	return res, err
}

func (a *RestAPI) localLogin(ctx context.Context, request AuthLocalUserLoginRequestObject) (AuthLocalUserLoginResponseObject, error) {
	idp, err := a.IdpStore.GetIdpById(ctx, request.Body.IdpId)
	if err != nil {
		msg := "Invalid Identity Provider"
		return AuthLocalUserLogin401JSONResponse{
			Message: &msg,
		}, nil
	}

	if !idp.IsLocal() {
		msg := "Identity Provider does not support password authentication"
		return AuthLocalUserLogin401JSONResponse{
			Message: &msg,
		}, nil
	}

	password := ""
	if request.Body.Password != nil {
		password = *request.Body.Password
	}

	user, tenantId, err := a.UserStore.GetUserByExternalId(ctx, idp.ID, local.NormalizeLogin(request.Body.Email))
	if err != nil {
		local.BurnVerify(password) // so an unknown email takes as long as a wrong password
		idp.NoteSignIn(ctx, audit.User("", local.NormalizeLogin(request.Body.Email)), nil, auth.ErrWrongPassword)
		msg := "Invalid credentials"
		return AuthLocalUserLogin401JSONResponse{
			Message: &msg,
		}, nil
	}

	who := audit.User(user.ID, user.Email)

	valid, err := a.LocalUserStore.VerifyPassword(ctx, user.ID, password)
	if err != nil {
		local.BurnVerify(password) // no credential on file: same cost as a wrong password
	}
	if err != nil || !valid {
		idp.NoteSignIn(ctx, who, nil, auth.ErrWrongPassword)
		msg := "Invalid credentials"
		return AuthLocalUserLogin401JSONResponse{
			Message: &msg,
		}, nil
	}

	// The same gate every provider's sign-in passes.
	if err := idp.Admit(user.Email, user); err != nil {
		idp.NoteSignIn(ctx, who, nil, err)
		msg := "You cannot sign in with this account. Contact your administrator."
		if errors.Is(err, auth.ErrUserDisabled) {
			msg = "This account has been disabled. Contact your administrator."
		}
		return AuthLocalUserLogin401JSONResponse{
			Message: &msg,
		}, nil
	}

	sess := session.New(tenantId, user.ID, user.Email)
	a.SessionManager.Put(ctx, session.StoreKey, sess)
	// A fresh session ID on privilege change defeats session fixation.
	err = a.SessionManager.RenewToken(ctx)
	idp.NoteSignIn(ctx, who, sess, err)
	if err != nil {
		return nil, err
	}

	return AuthLocalUserLogin200JSONResponse{
		Status: "SUCCESS",
	}, nil
}

// AuthIdpRedirect implements the GET /auth/login endpoint
func (a *RestAPI) AuthIdpRedirect(ctx context.Context, request AuthIdpRedirectRequestObject) (AuthIdpRedirectResponseObject, error) {
	idp, err := a.IdpStore.GetIdpById(ctx, request.Params.Idp)
	if err != nil {
		msg := "Identity Provider not found"
		return AuthIdpRedirect404JSONResponse{
			Message: &msg,
		}, nil
	}

	if idp.IsLocal() || !idp.Enabled {
		msg := "Identity Provider does not support SSO redirection"
		return AuthIdpRedirect404JSONResponse{
			Message: &msg,
		}, nil
	}

	returnTo := ""
	if request.Params.ReturnTo != nil {
		returnTo = *request.Params.ReturnTo
	}

	switch idp.Type {
	case auth.IdpTypeOIDC:
		ex, ok := exchangeFrom(ctx)
		if !ok {
			return nil, errors.New("sign-in start needs the HTTP exchange (WithExchange middleware)")
		}
		redirectURL, err := a.OIDC.Begin(ex.w, ex.r, idp.ID, returnTo)
		if errors.Is(err, apperr.ErrNotFound) {
			msg := "Identity Provider not found"
			return AuthIdpRedirect404JSONResponse{Message: &msg}, nil
		}
		if err != nil {
			return nil, err
		}
		return AuthIdpRedirect302Response{
			Headers: AuthIdpRedirect302ResponseHeaders{Location: redirectURL},
		}, nil
	default:
		msg := "Identity Provider does not support SSO redirection"
		return AuthIdpRedirect404JSONResponse{Message: &msg}, nil
	}
}

// AuthVerify implements the POST /auth/mfa/verify endpoint
func (a *RestAPI) AuthVerify(ctx context.Context, request AuthVerifyRequestObject) (AuthVerifyResponseObject, error) {
	// TODO: Phase 2 - Implement MFA verification (TOTP/WebAuthn)
	return AuthVerify200JSONResponse{
		Status: "SUCCESS",
	}, nil
}

// AuthMe implements the GET /auth/me endpoint
func (a *RestAPI) AuthMe(ctx context.Context, request AuthMeRequestObject) (AuthMeResponseObject, error) {
	sess, ok := session.FromContext(ctx)
	if !ok {
		return AuthMe401JSONResponse{}, nil
	}

	// Browser cookies outlive a disabled or signed-out-everywhere account.
	if _, err := a.Actors.Identity(ctx); errors.Is(err, actor.ErrUnauthenticated) {
		return AuthMe401JSONResponse{}, nil
	} else if err != nil {
		return nil, err
	}

	// Name and address come from the user's row, not the session: a rename, or
	// an identity provider updating the profile, shows without signing in again.
	u, err := a.UserStore.Get(ctx, sess.TenantID, sess.UserID)
	if err != nil {
		return nil, err
	}

	info, _ := session.AuthInfoFromContext(ctx)
	resp := AuthMe200JSONResponse{
		UserId:      sess.UserID,
		TenantId:    sess.TenantID,
		Email:       u.Email,
		DisplayName: u.DisplayName,
		AuthKind:    AuthAuthMeResponseAuthKind(info.Kind),
	}
	if info.DeviceID != "" {
		resp.DeviceId = &info.DeviceID
	}
	return resp, nil
}
