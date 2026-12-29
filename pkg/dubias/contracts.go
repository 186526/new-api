package dubias

type Options struct {
	Model     string `json:"model"`
	Protocol  string `json:"protocol"`
	Reasoning string `json:"reasoning,omitempty"`
	Budget    *int   `json:"budget,omitempty"`
	Tier      string `json:"tier,omitempty"`
	Parallel  bool   `json:"parallel"`
	Tokenizer bool   `json:"tokenizer"`
	Image     bool   `json:"image"`
}

type Price struct {
	Min    int `json:"min"`
	Max    int `json:"max"`
	Input  int `json:"input"`
	Output int `json:"output"`
}

type Estimate struct {
	Options
	Group     string `json:"group"`
	BuiltAt   string `json:"built_at"`
	Ticket    string `json:"ticket"`
	ExpiresAt int64  `json:"expires_at"`
	Detection *Price `json:"detection"`
	Typical   *Price `json:"typical"`
	Full      *Price `json:"full"`
}

type Attempt struct {
	Protocol      string `json:"protocol"`
	Status        int    `json:"status"`
	Reasoning     string `json:"reasoning,omitempty"`
	Tier          string `json:"tier,omitempty"`
	ConfirmedTier string `json:"confirmed_tier,omitempty"`
}

type Receipt struct {
	State    string    `json:"state"`
	Quota    *int      `json:"quota"`
	Extra    int       `json:"extra"`
	Attempts []Attempt `json:"attempts,omitempty"`
}

type Sample struct {
	Receipt
	Index    int    `json:"index"`
	Status   string `json:"status"`
	Numbers  int    `json:"numbers"`
	Duration int64  `json:"duration_ms"`
}

type ProbeResult struct {
	Status     string   `json:"status"`
	Models     []string `json:"models,omitempty"`
	Confidence float64  `json:"confidence"`
}

type ProbeUsage struct {
	Input    *int
	Protocol string
	Model    string
}
