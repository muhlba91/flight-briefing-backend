package api

import "context"

// WithOperatorText returns a shallow copy of Handler which answers text as the operator of the instance.
// text: Public plain text, empty without one.
func (h Handler) WithOperatorText(text string) Handler {
	h.operatorText = text
	return h
}

// GetAbout returns the public details of the instance. It needs no session and reads no database, so it must never
// hold anything of a user or of the reference data.
// ctx: The request context.
// request: The request without parameters.
func (h Handler) GetAbout(_ context.Context, _ GetAboutRequestObject) (GetAboutResponseObject, error) {
	var out GetAbout200JSONResponse
	if h.operatorText != "" {
		out.OperatorText = &h.operatorText
	}
	return out, nil
}
