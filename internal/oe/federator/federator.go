// SPDX-License-Identifier: Apache-2.0
// Copyright (c) 2026 Lanka Software Foundation

package federator

import (
	"context"
	stderrors "errors"
	"log/slog"

	"github.com/openndx/openndx/internal/oe/federator/operation"
	"github.com/openndx/openndx/internal/oe/internals/errors"
	"github.com/openndx/openndx/internal/oe/pkg/graphql"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/gqlerror"
)

// Federator splits consumer queries across providers and merges their responses.
// Prepare plans a query and Execute runs the plan. Whether the consumer may read
// what a plan reads is decided between the two, outside the Federator.
// Build one with New.
type Federator struct {
	deps Deps
	opts Options
	// targetTypes are the parsed targetArgTypes of opts.ArgMapping.
	targetTypes map[*graphql.ArgMapping]*ast.Type
}

// createErrorResponse creates a GraphQL error response with the given message and optional extensions
func createErrorResponse(message string, extensions map[string]interface{}) graphql.Response {
	errorMap := map[string]interface{}{
		"message": message,
	}
	if extensions != nil {
		errorMap["extensions"] = extensions
	}
	return graphql.Response{
		Data: nil,
		Errors: []interface{}{
			errorMap,
		},
	}
}

// createErrorResponseWithCode creates a GraphQL error response with a message and error code
func createErrorResponseWithCode(message string, code string) graphql.Response {
	return createErrorResponse(message, map[string]interface{}{
		"code": code,
	})
}

// Prepare parses the request's query, validates it against the active schema,
// normalizes it and plans the provider fetches that answer it. When the query
// can't be planned, it returns the error response to send instead of a plan.
func (f *Federator) Prepare(ctx context.Context, request graphql.Request) (*Plan, *graphql.Response) {
	// Errors in the consumer's query go back to the consumer but not into the
	// log: their messages can quote the query's values, such as a data owner's ID.
	query, parseErr := parseQuery(request.Query)
	if parseErr != nil {
		slog.InfoContext(ctx, "Failed to parse query")
		return nil, invalidQueryResponse(gqlerror.List{parseErr})
	}

	compiled, err := f.deps.Schemas.Active(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "Failed to load the active schema", "Error", err)
		return nil, &graphql.Response{
			Data: nil,
			Errors: []interface{}{
				&graphql.JSONError{
					Message: "No active schema found.",
				},
			},
		}
	}

	if errs := validateQuery(compiled.Schema, query); len(errs) > 0 {
		slog.InfoContext(ctx, "Query failed validation against the schema", "rules", failedRules(errs))
		return nil, invalidQueryResponse(errs)
	}

	op, err := operation.Build(compiled, query, request.OperationName, request.Variables)
	if err != nil {
		// An error in a variable can quote the variable's value.
		slog.InfoContext(ctx, "Failed to normalize query")
		return nil, operationErrorResponse(err)
	}

	plan, err := buildPlan(op, f.opts.ArgMapping, f.targetTypes)
	if err != nil {
		slog.InfoContext(ctx, "Failed to plan query", "Error", err)
		resp := createErrorResponseWithCode(err.Error(), errors.CodeBadRequest)
		return nil, &resp
	}
	return plan, nil
}

// operationErrorResponse reports an error from normalizing a validated query.
func operationErrorResponse(err error) *graphql.Response {
	var gqlErr *gqlerror.Error
	var resp graphql.Response
	switch {
	case stderrors.As(err, &gqlErr):
		return invalidQueryResponse(gqlerror.List{gqlErr})
	case stderrors.Is(err, operation.ErrUnsupportedOperation):
		resp = createErrorResponse("Only query operation is supported", nil)
	default:
		resp = createErrorResponseWithCode(err.Error(), errors.CodeBadRequest)
	}
	return &resp
}
