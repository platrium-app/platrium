package notifications

import "time"

// TypeAuditLogChanged is the type of AuditLogChanged.
const TypeAuditLogChanged Type = "AUDIT_LOG_CHANGED"

// AuditLogTopic is what to follow to hear of AuditLogChanged.
const AuditLogTopic = "audit_log"

// AuditLogChanged says that where the audit log of an organization goes changed, or whether
// it gets there, but not of which one. It is for the engines and workers, and for
// administrators who are looking at it.
type AuditLogChanged struct{}

func (AuditLogChanged) Type() Type { return TypeAuditLogChanged }

func (AuditLogChanged) Subject() (string, int64) { return AuditLogTopic, time.Now().UnixNano() }

func (AuditLogChanged) Live() bool { return true }
