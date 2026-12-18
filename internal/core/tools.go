package core

// ToolSettings are the admin-editable parameters of the research tools
// (web_search, web_fetch). Each run stores a copy (ToolSnapshot) taken when
// it starts, so later edits never change how a past run is interpreted.
type ToolSettings struct {
	SearchEnabled    bool   `json:"search_enabled"`
	SearchBackend    string `json:"search_backend"`     // default backend ID
	SearchMaxResults int    `json:"search_max_results"` // per call, 1-20
	FetchEnabled     bool   `json:"fetch_enabled"`
	FetchMaxChars    int    `json:"fetch_max_chars"` // page text returned to the model
	// MaxCallsPerRun caps web_search + web_fetch calls across one run
	// (all agents together); 0 means no limit.
	MaxCallsPerRun int `json:"max_calls_per_run"`
	// AllowedDomains, when non-empty, restricts search results and fetches
	// to these domains (and their subdomains). BlockedDomains always applies;
	// an entry may name a part of a site ("github.com/someorg"), which blocks
	// only the paths under it.
	AllowedDomains []string `json:"allowed_domains"`
	BlockedDomains []string `json:"blocked_domains"`
	// BlockedSearchTerms: web searches containing any of these (ignoring
	// case) are refused, e.g. "writeup" while a team plays a replayed CTF
	// whose answers are online.
	BlockedSearchTerms []string `json:"blocked_search_terms"`
	// NoBreakthroughPush turns off sharing members' breakthroughs with the
	// teammates working on the same goal (on by default; off for a
	// comparison run).
	NoBreakthroughPush bool `json:"no_breakthrough_push,omitempty"`
	// NoMemberChat turns off members messaging each other (on by default;
	// off for a comparison run).
	NoMemberChat bool `json:"no_member_chat,omitempty"`

	// Sandboxes: each team member (and single researcher) gets an isolated
	// computer; leaders can only read the team NAS.
	SandboxEnabled bool `json:"sandbox_enabled"`
	// SandboxMode is how agents' computers run: auto (gVisor when
	// installed, plain containers otherwise), runsc (gVisor), runc (plain
	// containers) or native (no isolation: commands run on the host, under
	// the account of the remote computer NativeComputer, in the sandbox
	// directories as the host sees them under NativeDataDir).
	SandboxMode       string `json:"sandbox_mode"`
	NativeComputer    string `json:"native_computer"`
	NativeDataDir     string `json:"native_data_dir"`
	SandboxMemoryMB   int    `json:"sandbox_memory_mb"`   // per sandbox
	SandboxCPUs       int    `json:"sandbox_cpus"`        // per sandbox
	SandboxTimeoutSec int    `json:"sandbox_timeout_sec"` // per command
	SandboxDiskMB     int    `json:"sandbox_disk_mb"`     // per workspace / NAS; 0: no limit
	SandboxMaxActive  int    `json:"sandbox_max_active"`  // running at once, platform-wide
}

// SearchBackendKind selects how a search backend is called.
type SearchBackendKind string

const (
	SearchSearxng SearchBackendKind = "searxng"
	SearchTavily  SearchBackendKind = "tavily"
	SearchBrave   SearchBackendKind = "brave"
	SearchSerper  SearchBackendKind = "serper"
	SearchCustom  SearchBackendKind = "custom" // any HTTP API returning JSON
)

// SearchBackend is a configured search service. The API key is stored
// encrypted and never returned; HasKey/KeyHint describe it.
type SearchBackend struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Kind    SearchBackendKind `json:"kind"`
	BaseURL string            `json:"base_url"` // SearXNG URL; for custom, the URL template
	// Custom HTTP backends. Placeholders: {query}, {max_results}, {api_key}.
	Method       string            `json:"method"`        // GET or POST
	BodyTemplate string            `json:"body_template"` // POST JSON body
	Headers      map[string]string `json:"headers"`
	ResultsPath  string            `json:"results_path"` // dot path to the result array; empty = top level
	TitleField   string            `json:"title_field"`
	URLField     string            `json:"url_field"`
	SnippetField string            `json:"snippet_field"`
	DateField    string            `json:"date_field"`
	// PricePerCall in USD, for the cost report (0 = free, e.g. SearXNG).
	PricePerCall float64 `json:"price_per_call"`

	HasKey  bool   `json:"has_key"`
	KeyHint string `json:"key_hint"`
}

// ToolSnapshot is the tool configuration a run used.
type ToolSnapshot struct {
	Settings ToolSettings `json:"settings"`
	// SandboxRuntime is the container runtime sandboxes used (runsc =
	// gVisor); empty when sandboxes were off or unavailable.
	SandboxRuntime string `json:"sandbox_runtime,omitempty"`
	// Remote lists the remote computers the team was authorized to use.
	Remote []RemoteRef `json:"remote,omitempty"`
	// Backend is the search backend used (no key); nil when search was off.
	Backend *SearchBackendRef `json:"backend,omitempty"`
}

type SearchBackendRef struct {
	ID   string            `json:"id"`
	Name string            `json:"name"`
	Kind SearchBackendKind `json:"kind"`
}

// ToolInfo describes a tool for the admin catalog.
type ToolInfo struct {
	Name        string `json:"name"`
	Group       string `json:"group"` // research | member | leader | commander
	Description string `json:"description"`
}

// ToolStat aggregates recorded tool calls.
type ToolStat struct {
	Name    string  `json:"name"`
	Backend string  `json:"backend,omitempty"`
	Calls   int     `json:"calls"`
	Errors  int     `json:"errors"`
	AvgMS   float64 `json:"avg_ms"`
	// Invalid: calls of tools that do not exist (names a model made up),
	// folded into one row; Examples are some of those names.
	Invalid  bool     `json:"invalid,omitempty"`
	Examples []string `json:"examples,omitempty"`
}
