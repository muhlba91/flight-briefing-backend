package transport

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"reflect"
	"strings"

	"github.com/labstack/echo/v5"

	"github.com/muhlba91/flight-briefing-backend/internal/api"
)

const unknownFieldPrefix = "json: unknown field "

// jsonBinder binds JSON bodies through the serializer, however their length is sent. The binder of Echo skips
// a body of length 0, so that a handler would get a zero value. Path and query parameters stay out of the body.
type jsonBinder struct{}

// Bind decodes the request body into target and answers 415 for another content type.
// c: The Echo request context.
// target: Pointer which receives the decoded body.
func (jsonBinder) Bind(c *echo.Context, target any) error {
	// without a type, the middleware has let only an empty body through
	if contentType := c.Request().Header.Get(echo.HeaderContentType); contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != echo.MIMEApplicationJSON {
			return echo.ErrUnsupportedMediaType
		}
	}
	return c.Echo().JSONSerializer.Deserialize(c, target)
}

type strictJSONSerializer struct {
	echo.DefaultJSONSerializer
}

// Deserialize decodes one JSON value into target and rejects unknown fields, null and trailing content.
// c: The Echo request context.
// target: Pointer which receives the decoded body.
func (s strictJSONSerializer) Deserialize(c *echo.Context, target any) error {
	raw, err := io.ReadAll(c.Request().Body)
	if err != nil {
		return bodyReadError(err)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(raw) == 0 {
		// io.EOF tells the generated code that an optional body is missing
		return echo.NewHTTPError(http.StatusBadRequest, "empty request body").Wrap(io.EOF)
	}
	if len(trimmed) == 0 {
		return echo.NewHTTPError(http.StatusBadRequest, "empty request body")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return echo.NewHTTPError(http.StatusBadRequest, "request body must not be null")
	}
	if isStructTarget(reflect.TypeOf(target)) && trimmed[0] != '{' {
		return echo.NewHTTPError(http.StatusBadRequest, "request body must be a JSON object")
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(target); err != nil {
		return classifyJSONDecodeError(err, raw)
	}
	if err = dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return echo.NewHTTPError(http.StatusBadRequest, "unexpected trailing json content")
	}

	if msgs := validateRequiredJSONFields(raw, reflect.TypeOf(target), ""); len(msgs) > 0 {
		return &validationBindError{messages: msgs, rawBody: raw}
	}
	return nil
}

// bodyReadError tells a body which arrived too slowly from a broken one.
func bodyReadError(err error) error {
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return echo.ErrRequestTimeout
	case echo.StatusCode(err) != 0:
		return err
	default:
		return echo.ErrBadRequest
	}
}

func isStructTarget(t reflect.Type) bool {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t != nil && t.Kind() == reflect.Struct
}

func classifyJSONDecodeError(err error, raw []byte) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		field := typeErr.Field
		var fieldPtr *string
		if field != "" {
			fieldPtr = &field
		}
		return &validationBindError{
			cause:   err,
			rawBody: raw,
			messages: []api.PlausibilityMessage{{
				Severity: api.MessageSeverityError,
				Code:     "invalid_field_type",
				Field:    fieldPtr,
				Message:  "field has an invalid type",
			}},
		}
	}
	if strings.HasPrefix(err.Error(), unknownFieldPrefix) {
		field := strings.Trim(strings.TrimPrefix(err.Error(), unknownFieldPrefix), `"`)
		var fieldPtr *string
		if field != "" {
			fieldPtr = &field
		}
		return &validationBindError{
			cause:   err,
			rawBody: raw,
			messages: []api.PlausibilityMessage{{
				Severity: api.MessageSeverityError,
				Code:     "unknown_field",
				Field:    fieldPtr,
				Message:  "unknown field is not allowed",
			}},
		}
	}
	return echo.NewHTTPError(http.StatusBadRequest, err.Error())
}

// wrapper is a field type which holds a value of another type, as a patch does.
type wrapper interface{ Wrapped() reflect.Type }

func validateRequiredJSONFields(raw []byte, targetType reflect.Type, prefix string) []api.PlausibilityMessage {
	if targetType != nil {
		if patch, ok := reflect.Zero(targetType).Interface().(wrapper); ok {
			targetType = patch.Wrapped()
		}
	}
	for targetType != nil && targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}
	if targetType == nil || targetType.Kind() != reflect.Struct {
		return nil
	}
	// skip custom JSON unmarshalers such as time.Time or uuid.UUID
	if targetType.PkgPath() != "github.com/muhlba91/flight-briefing-backend/internal/api" {
		return nil
	}

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil
	}

	msgs := make([]api.PlausibilityMessage, 0)
	for i := range targetType.NumField() {
		msgs = append(msgs, validateStructField(obj, targetType.Field(i), prefix)...)
	}
	return msgs
}

func validateStructField(
	obj map[string]json.RawMessage,
	sf reflect.StructField,
	prefix string,
) []api.PlausibilityMessage {
	if !sf.IsExported() {
		return nil
	}
	name, omitempty := parseJSONTag(sf.Tag.Get("json"))
	if name == "" || name == "-" {
		return nil
	}
	fieldPath := name
	if prefix != "" {
		fieldPath = prefix + "." + name
	}

	rawVal, exists := obj[name]
	isNull := exists && bytes.Equal(bytes.TrimSpace(rawVal), []byte("null"))
	isRequired := !omitempty && sf.Type.Kind() != reflect.Pointer && sf.Type.Kind() != reflect.Interface
	if isRequired && (!exists || isNull) {
		f := fieldPath
		return []api.PlausibilityMessage{{
			Severity: api.MessageSeverityError,
			Code:     "missing_required_field",
			Field:    &f,
			Message:  fieldPath + " is required",
		}}
	}
	if exists && !isNull {
		return validateRequiredJSONFields(rawVal, sf.Type, fieldPath)
	}
	return nil
}

func parseJSONTag(tag string) (string, bool) {
	if tag == "" {
		return "", false
	}
	parts := strings.Split(tag, ",")
	name := parts[0]
	omitempty := false
	for _, opt := range parts[1:] {
		if opt == "omitempty" {
			omitempty = true
		}
	}
	return name, omitempty
}
