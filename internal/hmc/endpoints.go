package hmc

import (
	"context"
	"net/http"
)

// Endpoint is one HMC API call. Path is relative to /api/public/v1/ and may
// hold "{id}" and a fixed query string.
type Endpoint struct {
	Method string
	Path   string
}

// The endpoints this client calls. Every method below uses one of them, so no
// path string exists outside this block.
var (
	epKeySelf              = Endpoint{http.MethodGet, "keys/self"}
	epRevokeSelf           = Endpoint{http.MethodPost, "keys/self/revoke"}
	epAppliance            = Endpoint{http.MethodGet, "appliance"}
	epTime                 = Endpoint{http.MethodGet, "time"}
	epTimezones            = Endpoint{http.MethodGet, "time/timezones"}
	epSetTimezone          = Endpoint{http.MethodPut, "time/timezone"}
	epNTP                  = Endpoint{http.MethodGet, "time/ntp"}
	epSetNTP               = Endpoint{http.MethodPut, "time/ntp"}
	epSyncNTP              = Endpoint{http.MethodPost, "time/ntp/sync"}
	epNTPStatus            = Endpoint{http.MethodGet, "time/ntp/status"}
	epPasswordMaxAge       = Endpoint{http.MethodGet, "users/password/maxAge"}
	epSetPasswordMaxAge    = Endpoint{http.MethodPut, "users/password/maxAge"}
	epResourceUsage        = Endpoint{http.MethodGet, "monitoring/resourceUsage"}
	epVolumes              = Endpoint{http.MethodGet, "monitoring/volumes"}
	epSyslog               = Endpoint{http.MethodGet, "monitoring/syslog"}
	epNodeExporter         = Endpoint{http.MethodGet, "monitoring/nodeExporter"}
	epServices             = Endpoint{http.MethodGet, "services?offset=0&limit=100"}
	epEvents               = Endpoint{http.MethodGet, "events?offset=0&limit=20"}
	epSupportBundles       = Endpoint{http.MethodGet, "supportBundles"}
	epSupportBundle        = Endpoint{http.MethodGet, "supportBundles/{id}"}
	epCreateSupportBundle  = Endpoint{http.MethodPost, "supportBundles"}
	epDeleteSupportBundle  = Endpoint{http.MethodDelete, "supportBundles/{id}"}
	epOpenSupportBundle    = Endpoint{http.MethodGet, "supportBundles/{id}/content"}
	epStartHardwareReport  = Endpoint{http.MethodPost, "logs/hardware/task"}
	epHardwareReportStatus = Endpoint{http.MethodGet, "logs/hardware/task"}
	epOpenHardwareReport   = Endpoint{http.MethodGet, "logs/hardware/file"}
	epRescanStorage        = Endpoint{http.MethodPost, "storage/rescan"}
	epReboot               = Endpoint{http.MethodPost, "appliance/reboot"}
	epShutdown             = Endpoint{http.MethodPost, "appliance/shutdown"}
)

// Endpoints lists every endpoint above, for the drift test.
var Endpoints = []Endpoint{
	epKeySelf, epRevokeSelf, epAppliance, epTime, epTimezones, epSetTimezone,
	epNTP, epSetNTP, epSyncNTP, epNTPStatus, epPasswordMaxAge, epSetPasswordMaxAge,
	epResourceUsage, epVolumes, epSyslog, epNodeExporter, epServices, epEvents,
	epSupportBundles, epSupportBundle, epCreateSupportBundle, epDeleteSupportBundle,
	epOpenSupportBundle, epStartHardwareReport, epHardwareReportStatus,
	epOpenHardwareReport, epRescanStorage, epReboot, epShutdown,
}

// Field names below copy the spec schemas.

// APIKeyInfo is the spec's ApiKeyInfo.
type APIKeyInfo struct {
	ID          string `json:"id"`
	CreatedBy   string `json:"createdBy"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Permission  struct {
		Scopes []string `json:"scopes"`
	} `json:"permission"`
	KeyType           string `json:"keyType"`
	Status            string `json:"status"`
	CreatedUtcUnix    int64  `json:"createdUtcUnix"`
	ExpiresUtcUnix    int64  `json:"expiresUtcUnix"`
	LastUsedMinuteUtc int64  `json:"lastUsedMinuteUtc"`
}

// ServerInfo is the subset of the spec's ServerInfo shown by the cards.
type ServerInfo struct {
	IPAddress                 string   `json:"ipAddress"`
	IPv4Addresses             []string `json:"ipv4Addresses"`
	HostName                  string   `json:"hostName"`
	ProductName               string   `json:"productName"`
	ProductVersion            string   `json:"productVersion"`
	HostManagerURL            string   `json:"hostManagerUrl"`
	ApplicationURL            string   `json:"applicationUrl"`
	ApplianceType             string   `json:"applianceType"`
	IsServerConfigured        bool     `json:"isServerConfigured"`
	IsSecurityOfficerEnabled  bool     `json:"isSecurityOfficerEnabled"`
	VeeamadminDefaultPassword bool     `json:"veeamadminHasDefaultPassword"`
}

// TimeInfo is the spec's TimeInfo.
type TimeInfo struct {
	UnixtimeUtc   int64  `json:"unixtimeUtc"`
	UnixtimeLocal int64  `json:"unixtimeLocal"`
	Timezone      string `json:"timezone"`
}

// NTPServer is the spec's NtpServer.
type NTPServer struct {
	Type    string   `json:"type"`
	Server  string   `json:"server"`
	Options []string `json:"options"`
}

// NTPConfig is the spec's NtpServerConfig. PUT replaces the whole list.
type NTPConfig struct {
	Servers []NTPServer `json:"servers"`
}

// PasswordAge is the spec's PasswordAgeSettings. -1 means never expires.
type PasswordAge struct {
	MaxAgeDays int `json:"maxAgeDays"`
}

// ResourceUsage is the spec's SystemResConsumption.
type ResourceUsage struct {
	LoadAverage1Min            float64 `json:"loadAverage1Min"`
	LoadAverage5Min            float64 `json:"loadAverage5Min"`
	LoadAverage15Min           float64 `json:"loadAverage15Min"`
	CPUCount                   int     `json:"cpuCount"`
	CPUTotalUsage              int     `json:"cpuTotalUsage"`
	TotalRAM                   int64   `json:"totalRam"`
	FreeRAM                    int64   `json:"freeRam"`
	TotalSwap                  int64   `json:"totalSwap"`
	FreeSwap                   int64   `json:"freeSwap"`
	IsStorageThresholdExceeded bool    `json:"isStorageThresholdExceeded"`
}

// StorageItem is the spec's StorageGroupItem.
type StorageItem struct {
	Name           string        `json:"name"`
	DisplayName    string        `json:"displayName"`
	ItemType       string        `json:"itemType"`
	TotalSizeBytes int64         `json:"totalSizeBytes"`
	UsedSizeBytes  int64         `json:"usedSizeBytes"`
	MountPoints    []string      `json:"mountPoints"`
	ChildItems     []StorageItem `json:"childItems"`
}

// StorageGroup is the spec's StorageGroup.
type StorageGroup struct {
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Items       []StorageItem `json:"storageGroupItems"`
}

// ForwardingStatus is the spec's RsyslogStatusInfo and NodeExporterStatusInfo.
type ForwardingStatus struct {
	Status                  string `json:"status"`
	IsEnabledLocally        bool   `json:"isEnabledLocally"`
	LastSuccessApplyTimeUtc int64  `json:"lastSuccessApplyTimeUtc"`
}

// Message is the spec's Message.
type Message struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// Service is the spec's LinuxServiceInfo.
type Service struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Activity    string    `json:"activity"`
	Messages    []Message `json:"messages"`
}

// ServiceList is the spec's LinuxServiceInfoList.
type ServiceList struct {
	Results    []Service `json:"results"`
	TotalCount int64     `json:"totalCount"`
}

// LogRecord is the spec's LogRecord.
type LogRecord struct {
	SeqNum       int64  `json:"seqNum"`
	TimestampUtc int64  `json:"timestampUtc"`
	UserName     string `json:"userName"`
	Description  string `json:"description"`
	Details      string `json:"details"`
	Severity     string `json:"severity"`
	EventType    string `json:"eventType"`
}

// LogRecords is the spec's LogRecordsResponse.
type LogRecords struct {
	Results    []LogRecord `json:"results"`
	TotalCount int64       `json:"totalCount"`
}

// TaskInfo is the spec's TaskInfo (one support bundle).
type TaskInfo struct {
	ID            string `json:"id"`
	Status        string `json:"status"` // InProgress, Success, Error
	FileSize      int64  `json:"fileSize"`
	FinishTimeUtc int64  `json:"finishTimeUtc"`
	ErrorMessage  string `json:"errorMessage"`
}

// HardwareTask is the subset of the spec's STaskQueueStatus.
type HardwareTask struct {
	UID                   string `json:"uid"`
	State                 string `json:"state"` // Pending, Running, Stopping, Completed
	CompleteReason        string `json:"tasksQueueCompleteReason"`
	CompleteReasonMessage string `json:"completeReasonMessage"`
	ErrorMessage          string `json:"errorMessage"`
	StartTime             int64  `json:"startTime"`
	EndTime               int64  `json:"endTime"`
}

// KeySelf describes the key the client uses.
func (c *Client) KeySelf(ctx context.Context) (APIKeyInfo, error) {
	var v APIKeyInfo
	return v, c.call(ctx, epKeySelf, nil, nil, &v)
}

// RevokeSelf revokes the key the client uses. Later calls answer 401.
func (c *Client) RevokeSelf(ctx context.Context) error {
	return c.call(ctx, epRevokeSelf, nil, nil, nil)
}

// Appliance returns the appliance metadata.
func (c *Client) Appliance(ctx context.Context) (ServerInfo, error) {
	var v ServerInfo
	return v, c.call(ctx, epAppliance, nil, nil, &v)
}

// Time returns the appliance clock and timezone.
func (c *Client) Time(ctx context.Context) (TimeInfo, error) {
	var v TimeInfo
	return v, c.call(ctx, epTime, nil, nil, &v)
}

// Timezones lists the timezone names the appliance accepts.
func (c *Client) Timezones(ctx context.Context) ([]string, error) {
	var v []string
	return v, c.call(ctx, epTimezones, nil, nil, &v)
}

// SetTimezone sets the appliance timezone.
func (c *Client) SetTimezone(ctx context.Context, tz string) error {
	return c.call(ctx, epSetTimezone, nil, map[string]string{"timezone": tz}, nil)
}

// NTP returns the NTP server list.
func (c *Client) NTP(ctx context.Context) (NTPConfig, error) {
	var v NTPConfig
	return v, c.call(ctx, epNTP, nil, nil, &v)
}

// SetNTP replaces the whole NTP server list.
func (c *Client) SetNTP(ctx context.Context, cfg NTPConfig) error {
	if cfg.Servers == nil {
		cfg.Servers = []NTPServer{}
	}
	return c.call(ctx, epSetNTP, nil, cfg, nil)
}

// SyncNTP asks the appliance to sync its clock now.
func (c *Client) SyncNTP(ctx context.Context) error {
	return c.call(ctx, epSyncNTP, nil, nil, nil)
}

// NTPStatus returns the appliance's NTP status text.
func (c *Client) NTPStatus(ctx context.Context) (string, error) {
	var v string
	return v, c.call(ctx, epNTPStatus, nil, nil, &v)
}

// PasswordMaxAge returns the password maximum age of every account.
func (c *Client) PasswordMaxAge(ctx context.Context) (int, error) {
	var v PasswordAge
	return v.MaxAgeDays, c.call(ctx, epPasswordMaxAge, nil, nil, &v)
}

// SetPasswordMaxAge sets the password maximum age of every account
// (-1: never expires).
func (c *Client) SetPasswordMaxAge(ctx context.Context, days int) error {
	return c.call(ctx, epSetPasswordMaxAge, nil, PasswordAge{MaxAgeDays: days}, nil)
}

// ResourceUsage returns CPU, memory and swap use.
func (c *Client) ResourceUsage(ctx context.Context) (ResourceUsage, error) {
	var v ResourceUsage
	return v, c.call(ctx, epResourceUsage, nil, nil, &v)
}

// Volumes returns the storage groups.
func (c *Client) Volumes(ctx context.Context) ([]StorageGroup, error) {
	var v []StorageGroup
	return v, c.call(ctx, epVolumes, nil, nil, &v)
}

// Syslog returns the syslog forwarding status.
func (c *Client) Syslog(ctx context.Context) (ForwardingStatus, error) {
	var v ForwardingStatus
	return v, c.call(ctx, epSyslog, nil, nil, &v)
}

// NodeExporter returns the node exporter status.
func (c *Client) NodeExporter(ctx context.Context) (ForwardingStatus, error) {
	var v ForwardingStatus
	return v, c.call(ctx, epNodeExporter, nil, nil, &v)
}

// Services lists the first 100 services.
func (c *Client) Services(ctx context.Context) (ServiceList, error) {
	var v ServiceList
	return v, c.call(ctx, epServices, nil, nil, &v)
}

// Events lists the 20 most recent events.
func (c *Client) Events(ctx context.Context) (LogRecords, error) {
	var v LogRecords
	return v, c.call(ctx, epEvents, nil, nil, &v)
}

// SupportBundles lists the support bundles kept on the appliance.
func (c *Client) SupportBundles(ctx context.Context) ([]TaskInfo, error) {
	var v []TaskInfo
	return v, c.call(ctx, epSupportBundles, nil, nil, &v)
}

// SupportBundle returns one support bundle.
func (c *Client) SupportBundle(ctx context.Context, id string) (TaskInfo, error) {
	var v TaskInfo
	return v, c.call(ctx, epSupportBundle, []string{id}, nil, &v)
}

// CreateSupportBundle starts a support bundle without the configuration
// database and returns its id.
func (c *Client) CreateSupportBundle(ctx context.Context) (string, error) {
	var id string
	return id, c.call(ctx, epCreateSupportBundle, nil, map[string]bool{"includeConfigDb": false}, &id)
}

// DeleteSupportBundle deletes one support bundle from the appliance.
func (c *Client) DeleteSupportBundle(ctx context.Context, id string) error {
	return c.call(ctx, epDeleteSupportBundle, []string{id}, nil, nil)
}

// StartHardwareReport starts a hardware report.
func (c *Client) StartHardwareReport(ctx context.Context) error {
	var ignored string
	return c.call(ctx, epStartHardwareReport, nil, nil, &ignored)
}

// HardwareReportStatus returns the hardware report task. ErrNotFound means
// no report was ever started.
func (c *Client) HardwareReportStatus(ctx context.Context) (HardwareTask, error) {
	var v HardwareTask
	return v, c.call(ctx, epHardwareReportStatus, nil, nil, &v)
}

// RescanStorage rescans the appliance storage.
func (c *Client) RescanStorage(ctx context.Context) error {
	return c.call(ctx, epRescanStorage, nil, nil, nil)
}

// Reboot reboots the appliance.
func (c *Client) Reboot(ctx context.Context) error {
	return c.call(ctx, epReboot, nil, nil, nil)
}

// Shutdown powers the appliance off.
func (c *Client) Shutdown(ctx context.Context) error {
	return c.call(ctx, epShutdown, nil, nil, nil)
}
