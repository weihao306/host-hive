package agents

import "host-hive/internal/server/schema"

type agentTaskLogRequest = schema.AgentTaskLogRequest           // @name server.agentTaskLogRequest
type agentTaskResponse = schema.AgentTaskResponse               // @name server.agentTaskResponse
type agentTaskResultRequest = schema.AgentTaskResultRequest     // @name server.agentTaskResultRequest
type apiStatus = schema.ApiStatus                               // @name server.apiStatus
type createEnrollmentRequest = schema.CreateEnrollmentRequest   // @name server.createEnrollmentRequest
type createEnrollmentResponse = schema.CreateEnrollmentResponse // @name server.createEnrollmentResponse
type enrollAgentRequest = schema.EnrollAgentRequest             // @name server.enrollAgentRequest
type enrollAgentResponse = schema.EnrollAgentResponse           // @name server.enrollAgentResponse
type apiError = schema.Error                                    // @name server.apiError
