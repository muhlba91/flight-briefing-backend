package api

import "context"

// Handler implements the operations of the API contract.
type Handler struct{}

// GetHealth reports that the API answers.
// ctx: The request context.
// request: The request without parameters.
func (Handler) GetHealth(_ context.Context, _ GetHealthRequestObject) (GetHealthResponseObject, error) {
	return GetHealth200JSONResponse{Status: Ok}, nil
}
