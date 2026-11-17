package ssl

import "github.com/gin-gonic/gin"

func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/ssl/dns-providers", s.ListDNSProviders)
	r.GET("/nodes/:id/ssl", s.GetSSLOverview)
	r.POST("/nodes/:id/ssl/preflight", s.SSLPreflight)
	r.POST("/nodes/:id/ssl/certificates", s.IssueSSLCertificate)
	r.GET("/nodes/:id/ssl/certificates/:certID", s.GetSSLCertificate)
	r.GET("/nodes/:id/ssl/certificates/:certID/file", s.GetSSLCertificateFile)
	r.POST("/nodes/:id/ssl/certificates/:certID/renew", s.RenewSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/reissue", s.ReissueSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/continue", s.ContinueSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/revoke", s.RevokeSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/cancel", s.CancelSSLCertificateTask)
	r.POST("/nodes/:id/ssl/certificates/:certID/deploy", s.DeploySSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/undeploy", s.UndeploySSLCertificate)
	r.DELETE("/nodes/:id/ssl/certificates/:certID", s.DeleteSSLCertificate)
	r.POST("/nodes/:id/ssl/acme/install", s.InstallAcme)
	r.POST("/nodes/:id/ssl/acme/upgrade", s.UpgradeAcme)
	r.POST("/nodes/:id/ssl/acme/renew-check", s.RenewCheckAcme)
	r.GET("/nodes/:id/ssl/settings", s.GetSSLSettings)
	r.PUT("/nodes/:id/ssl/settings", s.SaveSSLSettings)
	r.GET("/nodes/:id/ssl/credentials", s.ListDNSCredentials)
	r.POST("/nodes/:id/ssl/credentials", s.CreateDNSCredential)
	r.PUT("/nodes/:id/ssl/credentials/:credID", s.UpdateDNSCredential)
	r.DELETE("/nodes/:id/ssl/credentials/:credID", s.DeleteDNSCredential)
}
