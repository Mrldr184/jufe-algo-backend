package main

// Generated-router request error mapping (08 §1.5: every 4xx is problem+json).
//
// oapi-codegen reports request failures through two different hooks:
//   - body decoding  -> StrictHTTPServerOptions.RequestErrorHandlerFunc, which
//     newPrivateHandler already maps through httpapi.RequestErrorEncoder;
//   - path/query/header binding -> the router wrapper's StdHTTPServerOptions.
//     ErrorHandlerFunc, whose generated DEFAULT is http.Error (text/plain).
//
// privateapi.Handler() keeps that default, so an invalid UUID path parameter or a
// missing Idempotency-Key header answered "400 text/plain" while the contract says
// problem+json. The composition root therefore builds the mux with
// HandlerWithOptions and this encoder.

import (
	"errors"
	"fmt"
	"net/http"

	privateapi "jufe-algo/api/gen/go/private"
	"jufe-algo/internal/platform/problem"
)

// privateRequestErrorEncoder renders generated binding failures as 400 problem+json
// with the contract's INVALID_ARGUMENT code.
func privateRequestErrorEncoder() func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		problem.Write(w, r, problem.FromError(problem.ErrInvalid(requestErrorDetail(err))))
	}
}

// requestErrorDetail names the offending parameter. The raw value is never echoed:
// it is attacker-controlled and must not reach the response body or the logs.
func requestErrorDetail(err error) string {
	var invalid *privateapi.InvalidParamFormatError
	if errors.As(err, &invalid) {
		return fmt.Sprintf("参数 %s 格式不正确。", invalid.ParamName)
	}
	var requiredHeader *privateapi.RequiredHeaderError
	if errors.As(err, &requiredHeader) {
		return fmt.Sprintf("缺少必填请求头 %s。", requiredHeader.ParamName)
	}
	var requiredParam *privateapi.RequiredParamError
	if errors.As(err, &requiredParam) {
		return fmt.Sprintf("缺少必填参数 %s。", requiredParam.ParamName)
	}
	var tooMany *privateapi.TooManyValuesForParamError
	if errors.As(err, &tooMany) {
		return fmt.Sprintf("参数 %s 只能有一个值。", tooMany.ParamName)
	}
	return "请求参数格式不正确。"
}
