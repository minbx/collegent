package auditmod

// StartAuditRequest asks the auditor to review a finished run; empty
// endpoint/model use the project's auditor setting.
type StartAuditRequest struct {
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}
