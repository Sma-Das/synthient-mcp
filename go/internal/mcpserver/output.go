package mcpserver

import (
	"encoding/json"
	"fmt"

	synthientsdk "github.com/synthient/go-synthient/v2"
)

const (
	// maxToolOutputBytes caps every tool's serialized structured output.
	maxToolOutputBytes = 64 << 10
	// sampleEnvelopeBytes is reserved from the sample budget for the fields
	// around the events.
	sampleEnvelopeBytes = 2 << 10
)

var errOutputTooLarge = fmt.Errorf("tool output exceeds the 64 KiB limit")

// Output types use omitempty so null slices, empty strings and empty nested
// objects never reach the model, and they drop upstream fields that are
// internal identifiers or UI-only rendering data.

type AccountOutput struct {
	FirstName    string               `json:"first_name,omitempty"`
	LastName     string               `json:"last_name,omitempty"`
	Email        string               `json:"email,omitempty"`
	Organization *AccountOrganization `json:"organization,omitempty"`
	Scopes       []string             `json:"scopes,omitempty"`
	LookupQuota  AccountLookupQuota   `json:"lookup_quota"`
	Truncated    bool                 `json:"truncated,omitempty"`
}

type AccountOrganization struct {
	Name     string `json:"name,omitempty"`
	Relation string `json:"relation,omitempty"`
}

type AccountLookupQuota struct {
	Credits  int `json:"credits"`
	ResetsIn int `json:"resets_in"`
}

type IPLookupOutput struct {
	IPs       []IPOutput `json:"ips"`
	Total     int        `json:"total,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
}

type IPOutput struct {
	IP           string          `json:"ip"`
	Network      *IPNetwork      `json:"network,omitempty"`
	Location     *IPLocation     `json:"location,omitempty"`
	Intelligence *IPIntelligence `json:"intelligence,omitempty"`
	Truncated    bool            `json:"truncated,omitempty"`
}

type IPNetwork struct {
	ASN        int    `json:"asn,omitempty"`
	ISP        string `json:"isp,omitempty"`
	Type       string `json:"type,omitempty"`
	Org        string `json:"org,omitempty"`
	AbuseEmail string `json:"abuse_email,omitempty"`
	AbusePhone string `json:"abuse_phone,omitempty"`
	Domain     string `json:"domain,omitempty"`
}

type IPLocation struct {
	Country   string  `json:"country,omitempty"`
	State     string  `json:"state,omitempty"`
	City      string  `json:"city,omitempty"`
	Timezone  string  `json:"timezone,omitempty"`
	Latitude  float64 `json:"latitude,omitempty"`
	Longitude float64 `json:"longitude,omitempty"`
}

type IPIntelligence struct {
	RiskScore  int          `json:"risk_score"`
	Behavior   []string     `json:"behavior,omitempty"`
	Categories []string     `json:"categories,omitempty"`
	Devices    []IPDevice   `json:"devices,omitempty"`
	Providers  []IPProvider `json:"providers,omitempty"`
}

type IPDevice struct {
	OS       string `json:"os,omitempty"`
	Version  string `json:"version,omitempty"`
	LastSeen int64  `json:"last_seen,omitempty"`
}

type IPProvider struct {
	Provider string `json:"provider,omitempty"`
	Type     string `json:"type,omitempty"`
	LastSeen int64  `json:"last_seen,omitempty"`
}

type DomainOutput struct {
	Domain          string              `json:"domain"`
	Status          string              `json:"status,omitempty"`
	Stats           *DomainStats        `json:"stats,omitempty"`
	UniqueIPs       *DomainUniqueIPs    `json:"unique_ips,omitempty"`
	TopASN          *DomainTopASN       `json:"top_asn,omitempty"`
	TopSubdomains   []DomainSubdomain   `json:"top_subdomains,omitempty"`
	TopPorts        []DomainPort        `json:"top_ports,omitempty"`
	GeoDistribution []DomainCountry     `json:"geo_distribution,omitempty"`
	TimeSeries      []DomainTimePoint   `json:"time_series,omitempty"`
	ActivityStats   *DomainActivity     `json:"activity_stats,omitempty"`
	RecentEvents    []DomainRecentEvent `json:"recent_events,omitempty"`
	Truncated       bool                `json:"truncated,omitempty"`
}

type DomainStats struct {
	Events24H      int `json:"events_24h"`
	TotalEvents30D int `json:"total_events_30d"`
}

type DomainUniqueIPs struct {
	Value24H int `json:"value_24h"`
	Value30D int `json:"value_30d"`
}

type DomainTopASN struct {
	ASN    int `json:"asn"`
	Events int `json:"events"`
}

type DomainSubdomain struct {
	Subdomain string `json:"subdomain"`
	Count     int    `json:"count"`
}

type DomainPort struct {
	Port  int `json:"port"`
	Count int `json:"count"`
}

type DomainCountry struct {
	CountryCode string `json:"country_code"`
	UniqueIPs   int    `json:"unique_ips"`
	Events      int    `json:"events"`
}

type DomainTimePoint struct {
	Date      int `json:"date"`
	Events    int `json:"events"`
	UniqueIPs int `json:"unique_ips"`
}

type DomainActivity struct {
	PeakHour      int    `json:"peak_hour"`
	QuietHour     int    `json:"quiet_hour"`
	MedianPerHour int    `json:"median_per_hour"`
	P95PerHour    int    `json:"p95_per_hour"`
	Cadence       string `json:"cadence,omitempty"`
}

type DomainRecentEvent struct {
	Timestamp       int    `json:"timestamp,omitempty"`
	SourceIPMasked  string `json:"source_ip_masked,omitempty"`
	TargetSubdomain string `json:"target_subdomain,omitempty"`
	Port            int    `json:"port,omitempty"`
	CountryCode     string `json:"country_code,omitempty"`
}

type FeedSnapshotsOutput struct {
	Stream     string             `json:"stream"`
	Feeds      []FeedSnapshotItem `json:"feeds"`
	NextCursor string             `json:"next_cursor,omitempty"`
	Truncated  bool               `json:"truncated,omitempty"`
}

type FeedSnapshotItem struct {
	ID           string `json:"id,omitempty"`
	Kind         string `json:"kind,omitempty"`
	Date         string `json:"date,omitempty"`
	Hour         *int   `json:"hour,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	RowCount     int64  `json:"row_count"`
	Checksum     string `json:"checksum,omitempty"`
	CreatedAt    int64  `json:"created_at,omitempty"`
	DownloadPath string `json:"download_path,omitempty"`
}

type FeedSnapshotMetaOutput struct {
	Stream    string              `json:"stream"`
	Kind      string              `json:"kind,omitempty"`
	Hour      *int                `json:"hour,omitempty"`
	ID        string              `json:"id,omitempty"`
	Format    string              `json:"format,omitempty"`
	Date      int64               `json:"date,omitempty"`
	CreatedAt int64               `json:"created_at,omitempty"`
	Size      int64               `json:"size"`
	Rows      int64               `json:"rows"`
	Checksum  string              `json:"checksum,omitempty"`
	Schema    *FeedSnapshotSchema `json:"schema,omitempty"`
	Truncated bool                `json:"truncated,omitempty"`
}

type FeedSnapshotSchema struct {
	Fields []FeedSnapshotField `json:"fields,omitempty"`
}

type FeedSnapshotField struct {
	Name string `json:"name"`
	Type string `json:"type,omitempty"`
}

func toAccountOutput(account synthientsdk.Account) AccountOutput {
	output := AccountOutput{
		FirstName:   account.FirstName,
		LastName:    account.LastName,
		Email:       account.Email,
		Scopes:      nonEmptyStrings(account.Scopes),
		LookupQuota: AccountLookupQuota{Credits: account.LookupQuota.Credits, ResetsIn: account.LookupQuota.ResetsIn},
	}
	if account.Organization.Name != "" || account.Organization.Relation != "" {
		output.Organization = &AccountOrganization{Name: account.Organization.Name, Relation: account.Organization.Relation}
	}
	return output
}

func fitAccount(output *AccountOutput) error {
	return fitWithin(output, maxToolOutputBytes, func() { output.Truncated = true },
		func(excess int) { output.Scopes = shrinkTail(output.Scopes, excess) },
	)
}

func toIPOutput(ip synthientsdk.IP) IPOutput {
	output := IPOutput{IP: ip.IP}
	network := IPNetwork{
		ASN: ip.Network.Asn, ISP: ip.Network.Isp, Type: ip.Network.Type, Org: ip.Network.Org,
		AbuseEmail: ip.Network.AbuseEmail, AbusePhone: ip.Network.AbusePhone, Domain: ip.Network.Domain,
	}
	if network != (IPNetwork{}) {
		output.Network = &network
	}
	location := IPLocation{
		Country: ip.Location.Country, State: ip.Location.State, City: ip.Location.City,
		Timezone: ip.Location.Timezone, Latitude: ip.Location.Latitude, Longitude: ip.Location.Longitude,
	}
	if location != (IPLocation{}) {
		output.Location = &location
	}
	intelligence := IPIntelligence{
		RiskScore:  ip.Intelligence.RiskScore,
		Behavior:   nonEmptyStrings(ip.Intelligence.Behavior),
		Categories: nonEmptyStrings(ip.Intelligence.Categories),
	}
	for _, device := range ip.Intelligence.Devices {
		if item := (IPDevice{OS: device.OS, Version: device.Version, LastSeen: device.LastSeen}); item != (IPDevice{}) {
			intelligence.Devices = append(intelligence.Devices, item)
		}
	}
	for _, provider := range ip.Intelligence.Providers {
		if item := (IPProvider{Provider: provider.Provider, Type: provider.Type, LastSeen: provider.LastSeen}); item != (IPProvider{}) {
			intelligence.Providers = append(intelligence.Providers, item)
		}
	}
	if intelligence.RiskScore != 0 || len(intelligence.Behavior) > 0 || len(intelligence.Categories) > 0 || len(intelligence.Devices) > 0 || len(intelligence.Providers) > 0 {
		output.Intelligence = &intelligence
	}
	return output
}

// fitIP trims one address's intelligence lists so it fits within limit.
func fitIP(output *IPOutput, limit int) error {
	trim := func(apply func(*IPIntelligence, int)) func(int) {
		return func(excess int) {
			if output.Intelligence != nil {
				apply(output.Intelligence, excess)
			}
		}
	}
	return fitWithin(output, limit, func() { output.Truncated = true },
		trim(func(in *IPIntelligence, excess int) { in.Devices = shrinkTail(in.Devices, excess) }),
		trim(func(in *IPIntelligence, excess int) { in.Providers = shrinkTail(in.Providers, excess) }),
		trim(func(in *IPIntelligence, excess int) { in.Categories = shrinkTail(in.Categories, excess) }),
		trim(func(in *IPIntelligence, excess int) { in.Behavior = shrinkTail(in.Behavior, excess) }),
	)
}

// toIPOutputs converts addresses and keeps as many as fit within limit,
// recording the original total when any are dropped.
func toIPOutputs(ips []synthientsdk.IP, limit int) ([]IPOutput, int, bool, error) {
	outputs := make([]IPOutput, len(ips))
	for index, ip := range ips {
		outputs[index] = toIPOutput(ip)
	}
	wrapper := IPLookupOutput{IPs: outputs}
	err := fitWithin(&wrapper, limit, func() { wrapper.Truncated, wrapper.Total = true, len(ips) },
		func(int) {
			// A single oversized address is trimmed internally rather than dropped.
			if len(wrapper.IPs) > 0 {
				_ = fitIP(&wrapper.IPs[0], limit-jsonSize(IPLookupOutput{Total: len(ips), Truncated: true}))
			}
		},
		func(excess int) { wrapper.IPs = shrinkTail(wrapper.IPs, excess) },
	)
	return wrapper.IPs, wrapper.Total, wrapper.Truncated, err
}

func toDomainOutput(domain synthientsdk.Domain) DomainOutput {
	output := DomainOutput{Domain: domain.Domain, Status: domain.Status}
	if domain.Stats.Events24H != 0 || domain.Stats.TotalEvents30D != 0 {
		output.Stats = &DomainStats{Events24H: domain.Stats.Events24H, TotalEvents30D: domain.Stats.TotalEvents30D}
	}
	if domain.UniqueIPs.Value24H != 0 || domain.UniqueIPs.Value30D != 0 {
		output.UniqueIPs = &DomainUniqueIPs{Value24H: domain.UniqueIPs.Value24H, Value30D: domain.UniqueIPs.Value30D}
	}
	if domain.TopASN.ASN != 0 || domain.TopASN.Events != 0 {
		output.TopASN = &DomainTopASN{ASN: domain.TopASN.ASN, Events: domain.TopASN.Events}
	}
	for _, item := range domain.TopSubdomains {
		output.TopSubdomains = append(output.TopSubdomains, DomainSubdomain{Subdomain: item.Subdomain, Count: item.Count})
	}
	for _, item := range domain.TopPorts {
		output.TopPorts = append(output.TopPorts, DomainPort{Port: item.Port, Count: item.Count})
	}
	for _, item := range domain.GeoDistribution {
		output.GeoDistribution = append(output.GeoDistribution, DomainCountry{CountryCode: item.CountryCode, UniqueIPs: item.UniqueIPs, Events: item.Events})
	}
	for _, item := range domain.TimeSeries {
		output.TimeSeries = append(output.TimeSeries, DomainTimePoint{Date: item.Date, Events: item.Events, UniqueIPs: item.UniqueIPs})
	}
	activity := DomainActivity{
		PeakHour: domain.ActivityStats.PeakHour, QuietHour: domain.ActivityStats.QuietHour,
		MedianPerHour: domain.ActivityStats.MedianPerHour, P95PerHour: domain.ActivityStats.P95PerHour,
		Cadence: domain.ActivityStats.Cadence,
	}
	if activity != (DomainActivity{}) {
		output.ActivityStats = &activity
	}
	for _, item := range domain.RecentEvents {
		event := DomainRecentEvent{
			Timestamp: item.Timestamp, SourceIPMasked: item.SourceIPMasked, TargetSubdomain: item.TargetSubdomain,
			Port: item.Port, CountryCode: item.CountryCode,
		}
		if event != (DomainRecentEvent{}) {
			output.RecentEvents = append(output.RecentEvents, event)
		}
	}
	return output
}

// fitDomain trims the longest, least essential lists first.
func fitDomain(output *DomainOutput) error {
	return fitWithin(output, maxToolOutputBytes, func() { output.Truncated = true },
		func(excess int) { output.RecentEvents = shrinkTail(output.RecentEvents, excess) },
		func(excess int) { output.TimeSeries = shrinkTail(output.TimeSeries, excess) },
		func(excess int) { output.GeoDistribution = shrinkTail(output.GeoDistribution, excess) },
		func(excess int) { output.TopSubdomains = shrinkTail(output.TopSubdomains, excess) },
		func(excess int) { output.TopPorts = shrinkTail(output.TopPorts, excess) },
	)
}

func toFeedSnapshotsOutput(page synthientsdk.FeedSnapshotsPage, stream string) FeedSnapshotsOutput {
	output := FeedSnapshotsOutput{Stream: stream, Feeds: make([]FeedSnapshotItem, 0, len(page.Feeds)), NextCursor: page.NextCursor}
	for _, feed := range page.Feeds {
		output.Feeds = append(output.Feeds, FeedSnapshotItem{
			ID: feed.ID, Kind: feed.Kind, Date: feed.Date, Hour: feed.Hour, SizeBytes: feed.SizeBytes,
			RowCount: feed.RowCount, Checksum: feed.Checksum, CreatedAt: feed.CreatedAt, DownloadPath: feed.DownloadPath,
		})
	}
	return output
}

func fitFeedSnapshots(output *FeedSnapshotsOutput) error {
	return fitWithin(output, maxToolOutputBytes, func() { output.Truncated = true },
		func(excess int) { output.Feeds = shrinkTail(output.Feeds, excess) },
	)
}

func toFeedSnapshotMetaOutput(meta synthientsdk.FeedSnapshotMeta, stream string) FeedSnapshotMetaOutput {
	output := FeedSnapshotMetaOutput{
		Stream: stream, Kind: meta.Kind, Hour: meta.Hour, ID: meta.ID, Format: meta.Format, Date: meta.Date,
		CreatedAt: meta.CreatedAt, Size: meta.Size, Rows: meta.Rows, Checksum: meta.Checksum,
	}
	var fields []FeedSnapshotField
	for _, field := range meta.Schema.Fields {
		if field.Name != "" || field.Type != "" {
			fields = append(fields, FeedSnapshotField{Name: field.Name, Type: field.Type})
		}
	}
	if len(fields) > 0 {
		output.Schema = &FeedSnapshotSchema{Fields: fields}
	}
	return output
}

func fitFeedSnapshotMeta(output *FeedSnapshotMetaOutput) error {
	return fitWithin(output, maxToolOutputBytes, func() { output.Truncated = true },
		func(excess int) {
			if output.Schema != nil {
				output.Schema.Fields = shrinkTail(output.Schema.Fields, excess)
			}
		},
	)
}

// compactEventValue drops null values, empty strings, empty arrays and empty
// objects from object members, recursively. Array elements keep their
// positions. It reports false when the value itself is empty.
func compactEventValue(value any) (any, bool) {
	switch typed := value.(type) {
	case nil:
		return nil, false
	case string:
		return typed, typed != ""
	case map[string]any:
		compacted := make(map[string]any, len(typed))
		for key, item := range typed {
			if item, keep := compactEventValue(item); keep {
				compacted[key] = item
			}
		}
		return compacted, len(compacted) > 0
	case []any:
		if len(typed) == 0 {
			return typed, false
		}
		compacted := make([]any, len(typed))
		for index, item := range typed {
			compacted[index], _ = compactEventValue(item)
		}
		return compacted, true
	default:
		return value, true
	}
}

func compactEvents(events []map[string]any) []map[string]any {
	compacted := make([]map[string]any, 0, len(events))
	for _, event := range events {
		if value, keep := compactEventValue(event); keep {
			compacted = append(compacted, value.(map[string]any))
		}
	}
	return compacted
}

func fitSample(output *SampleStreamOutput) error {
	err := fitWithin(output, maxToolOutputBytes-sampleEnvelopeBytes, func() { output.Truncated = true },
		func(excess int) { output.Events = shrinkTail(output.Events, excess) },
	)
	output.Count = len(output.Events)
	return err
}

// fitWithin shrinks value, a pointer, until its JSON encoding fits within
// limit. It calls markTruncated before the first trim and then applies each
// trim in order with the remaining excess, stopping as soon as the value
// fits. It returns errOutputTooLarge when the trims cannot make it fit.
func fitWithin(value any, limit int, markTruncated func(), trims ...func(excess int)) error {
	size := jsonSize(value)
	if size <= limit {
		return nil
	}
	markTruncated()
	for _, trim := range trims {
		if size = jsonSize(value); size <= limit {
			return nil
		}
		trim(size - limit)
	}
	if jsonSize(value) > limit {
		return errOutputTooLarge
	}
	return nil
}

// shrinkTail removes trailing items until at least excess bytes of encoded
// JSON, counting separators, are gone.
func shrinkTail[T any](items []T, excess int) []T {
	for len(items) > 0 && excess > 0 {
		excess -= jsonSize(items[len(items)-1]) + 1
		items = items[:len(items)-1]
	}
	return items
}

func jsonSize(value any) int {
	encoded, err := json.Marshal(value)
	if err != nil {
		return int(^uint(0) >> 1)
	}
	return len(encoded)
}

func nonEmptyStrings(values []string) []string {
	var result []string
	for _, value := range values {
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}
