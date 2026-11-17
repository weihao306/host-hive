package auth

import "host-hive/internal/server/schema"

type apiStatus = schema.ApiStatus                               // @name server.apiStatus
type authStatusResponse = schema.AuthStatusResponse             // @name server.authStatusResponse
type changeCredentialsRequest = schema.ChangeCredentialsRequest // @name server.changeCredentialsRequest
type loginRequest = schema.LoginRequest                         // @name server.loginRequest
type apiError = schema.ApiError                                 // @name server.apiError
