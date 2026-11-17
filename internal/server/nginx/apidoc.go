package nginx

import "host-hive/internal/server/schema"

type nginxConfirmedRequest = schema.NginxConfirmedRequest   // @name server.nginxConfirmedRequest
type nginxOperationResponse = schema.NginxOperationResponse // @name server.nginxOperationResponse
type taskAcceptedResponse = schema.TaskAcceptedResponse     // @name server.taskAcceptedResponse
type apiError = schema.Error                                // @name server.apiError
