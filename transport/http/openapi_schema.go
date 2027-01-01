package http

import (
	"fmt"
	"net/http"
	"reflect"

	"github.com/pangolin-framework/pangolin/internal/jsonschema"
)

type endpointSchemaMeta struct {
	reqType       reflect.Type
	queryType     reflect.Type
	resType       reflect.Type
	successStatus int
}

type schemaMetaProvider interface {
	openAPISchemaMeta() endpointSchemaMeta
}

type schemaWrappedHandler struct {
	inner http.Handler
	meta  endpointSchemaMeta
}

func (h schemaWrappedHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.inner.ServeHTTP(w, r)
}

func (h schemaWrappedHandler) openAPISchemaMeta() endpointSchemaMeta {
	return h.meta
}

func wrapEndpointSchema(h http.Handler, meta endpointSchemaMeta) http.Handler {
	if h == nil {
		return nil
	}
	return schemaWrappedHandler{inner: h, meta: meta}
}

func isEmptyStructType(t reflect.Type) bool {
	if t == nil {
		return true
	}
	for t.Kind() == reflect.Ptr && t.Name() == "" {
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct && t.NumField() == 0
}

func typeFromHint(v any) reflect.Type {
	if v == nil {
		return nil
	}
	if t, ok := v.(reflect.Type); ok {
		return t
	}
	return reflect.TypeOf(v)
}

func resolveHandlerSchemaMeta(handler http.Handler, rm RouteMeta) (endpointSchemaMeta, error) {
	var meta endpointSchemaMeta
	if p, ok := handler.(schemaMetaProvider); ok {
		meta = p.openAPISchemaMeta()
	}
	if rm.RequestBody != nil {
		meta.reqType = typeFromHint(rm.RequestBody)
	}
	if rm.QueryParams != nil {
		meta.queryType = typeFromHint(rm.QueryParams)
	}
	if rm.ResponseBody != nil {
		meta.resType = typeFromHint(rm.ResponseBody)
	}
	if rm.SuccessStatus > 0 {
		meta.successStatus = rm.SuccessStatus
	}
	// Validate compilability eagerly at route registration time so bad DTOs fail fast.
	if meta.reqType != nil && !isEmptyStructType(meta.reqType) {
		if _, err := jsonschema.CompileOpenAPIType(meta.reqType); err != nil {
			return endpointSchemaMeta{}, fmt.Errorf("%w: request schema: %v", ErrInvalidVersion, err)
		}
	}
	if meta.resType != nil && meta.successStatus != http.StatusNoContent && !isEmptyStructType(meta.resType) {
		if _, err := jsonschema.CompileOpenAPIType(meta.resType); err != nil {
			return endpointSchemaMeta{}, fmt.Errorf("%w: response schema: %v", ErrInvalidVersion, err)
		}
	}
	if meta.queryType != nil {
		if _, err := buildQueryOpenAPIParams(meta.queryType); err != nil {
			return endpointSchemaMeta{}, fmt.Errorf("%w: query parameters: %v", ErrInvalidVersion, err)
		}
	}
	return meta, nil
}
