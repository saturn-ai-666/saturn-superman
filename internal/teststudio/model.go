// Package teststudio holds the durable, tool-independent model used by
// Superman's mobile test workspace. The SpecX execution adapter supplies the
// real device and queue execution while this package keeps the contract data.
package teststudio

import "time"

// Platform is a supported mobile platform.
type Platform string

const (
	Android Platform = "android"
	IOS     Platform = "ios"
)

// Project is the persisted test workspace shown by the desktop client.
type Project struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	SourcePaths []SourcePath `json:"source_paths,omitempty"`
	CaseSources []CaseSource `json:"case_sources,omitempty"`
	Cases       []Case       `json:"cases,omitempty"`
	// Mappings are reusable interface-to-screen bindings. They describe the
	// relationship, not a fixed runtime value; every regression run reads the
	// current response and the current screen before evaluating the rule.
	Mappings  []FieldMapping `json:"field_mappings,omitempty"`
	CreatedAt time.Time      `json:"created_at"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// SourcePath describes an application source directory or source archive.
type SourcePath struct {
	Path         string    `json:"path"`
	Kind         string    `json:"kind"` // directory, archive, file
	AddedAt      time.Time `json:"added_at"`
	FileCount    int       `json:"file_count"`
	AndroidFiles int       `json:"android_files"`
	IOSFiles     int       `json:"ios_files"`
	APIHints     int       `json:"api_hints"`
}

// CaseSource records where a group of cases came from.
type CaseSource struct {
	Path       string    `json:"path"`
	Kind       string    `json:"kind"` // xlsx, json, yaml, markdown
	Sheet      string    `json:"sheet,omitempty"`
	ImportedAt time.Time `json:"imported_at"`
	CaseCount  int       `json:"case_count"`
}

// Case follows the minimum SpecX execution-case contract while adding the
// network and visual assertions Superman can collect during execution.
type Case struct {
	CaseID              string               `json:"case_id"`
	Platforms           []Platform           `json:"platforms"`
	CaseName            string               `json:"case_name"`
	TestPage            TestPage             `json:"test_page"`
	SheetName           string               `json:"sheet_name"`
	Module              string               `json:"module"`
	Feature             string               `json:"feature"`
	Priority            string               `json:"priority"`
	Source              SourceInfo           `json:"source"`
	RequirementSources  RequirementSources   `json:"requirement_sources"`
	Preconditions       Preconditions        `json:"preconditions"`
	Steps               []Step               `json:"steps"`
	ExpectedResult      ExpectedResult       `json:"expected_result"`
	Remarks             string               `json:"remarks"`
	AccountRequirements []AccountRequirement `json:"account_requirements"`
	McokURL             string               `json:"mcokurl"`
	MockDate            string               `json:"mockdate"`
	PlatformExecution   PlatformExecution    `json:"platform_execution"`
	DataRequirements    []string             `json:"data_requirements"`
	Transaction         Transaction          `json:"transaction"`
	ControllerInputs    []ControllerInput    `json:"controller_inputs"`
	UserInputRequired   []string             `json:"user_input_required"`
	MockCandidates      []string             `json:"mock_candidates"`
	NetworkAssertions   []NetworkAssertion   `json:"network_assertions,omitempty"`
	VisualAssertions    []VisualAssertion    `json:"visual_assertions,omitempty"`
	FinalStatusRules    FinalStatusRules     `json:"final_status_rules"`
}

type TestPage struct {
	Image           string `json:"image"`
	SourceType      string `json:"source_type"`
	SourceReference string `json:"source_reference"`
}

type SourceInfo struct {
	GeneratedAt     string   `json:"generated_at"`
	Generator       string   `json:"generator"`
	Type            string   `json:"type"`
	ExperienceIDs   []string `json:"experience_ids"`
	MatchedKeywords []string `json:"matched_keywords"`
	Derivation      string   `json:"derivation"`
	StaleReason     string   `json:"stale_reason"`
}

type RequirementSources struct {
	TechnicalDesign  []SourceReference `json:"technical_design"`
	AcceptanceDesign []SourceReference `json:"acceptance_design"`
	GeneratedSheet   GeneratedSheet    `json:"generated_sheet"`
}

type SourceReference struct {
	URL            string `json:"url"`
	Section        string `json:"section"`
	QuoteOrSummary string `json:"quote_or_summary"`
}

type GeneratedSheet struct {
	URL       string `json:"url"`
	SheetName string `json:"sheet_name"`
	Row       int    `json:"row"`
}

type Preconditions struct {
	SourceText   string   `json:"source_text"`
	Requirements []string `json:"requirements"`
}

type Step struct {
	Index             int                 `json:"index"`
	SourceText        string              `json:"source_text"`
	Action            string              `json:"action"`
	TargetScreen      string              `json:"target_screen"`
	LocatorCandidates []LocatorCandidate  `json:"locator_candidates"`
	InputSource       string              `json:"input_source"`
	WaitFor           string              `json:"wait_for"`
	Assertion         string              `json:"assertion"`
	Evidence          EvidenceRequirement `json:"evidence"`
}

type LocatorCandidate struct {
	Strategy             string `json:"strategy"`
	Value                string `json:"value"`
	Priority             int    `json:"priority"`
	Fragility            string `json:"fragility"`
	AutomationSupplement bool   `json:"automation_supplement,omitempty"`
}

type EvidenceRequirement struct {
	Screenshot          bool   `json:"screenshot"`
	StructuredPreferred bool   `json:"structured_preferred"`
	FallbackAllowed     bool   `json:"fallback_allowed"`
	AssertionBasis      string `json:"assertion_basis"`
}

type ExpectedResult struct {
	SourceText string   `json:"source_text"`
	Assertions []string `json:"assertions"`
}

type AccountRequirement struct {
	Permission        string `json:"permission"`
	BusinessCondition string `json:"business_condition"`
	Platform          string `json:"platform"`
	Required          bool   `json:"required"`
}

type PlatformExecution struct {
	Android ExecutionTarget `json:"android"`
	IOS     ExecutionTarget `json:"ios"`
}

type ExecutionTarget struct {
	Executor    string   `json:"executor"`
	Result      string   `json:"result"`
	Screenshots []string `json:"screenshots"`
}

type Transaction struct {
	IsTransaction    bool   `json:"is_transaction"`
	PasswordRequired bool   `json:"password_required"`
	IrreversibleRisk string `json:"irreversible_risk"`
}

type ControllerInput struct {
	Type               string   `json:"type"`
	Source             string   `json:"source"`
	ProfileSource      string   `json:"profile_source"`
	MobileSource       string   `json:"mobile_source"`
	AutoFill           bool     `json:"auto_fill"`
	Methods            []string `json:"methods"`
	ManualAllowedAfter string   `json:"manual_allowed_after"`
}

type NetworkAssertion struct {
	Name      string               `json:"name,omitempty"`
	AfterStep int                  `json:"after_step"`
	Request   NetworkRequestMatch  `json:"request"`
	Response  NetworkResponseMatch `json:"response"`
	Screen    ScreenValueMatch     `json:"screen"`
	Transform map[string]string    `json:"transform,omitempty"`
	Rule      string               `json:"rule"`
	Evidence  []string             `json:"evidence"`
}

type NetworkRequestMatch struct {
	Method string `json:"method"`
	Host   string `json:"host,omitempty"`
	Path   string `json:"path"`
}

type NetworkResponseMatch struct {
	JSONPath     string `json:"json_path"`
	ExpectedType string `json:"expected_type,omitempty"`
}

type ScreenValueMatch struct {
	Locator string `json:"locator"`
	Extract string `json:"extract"`
}

// FieldMapping is the durable, reusable form of an interface/UI binding.
// AI may suggest one, but a person can create and maintain it without any
// model connection. Values are deliberately absent: they are captured during
// each run and then asserted against one another.
type FieldMapping struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	Request   NetworkRequestMatch  `json:"request"`
	Response  NetworkResponseMatch `json:"response"`
	Screen    ScreenValueMatch     `json:"screen"`
	Transform map[string]string    `json:"transform,omitempty"`
	Rule      string               `json:"rule"`
	CreatedAt time.Time            `json:"created_at"`
	UpdatedAt time.Time            `json:"updated_at"`
}

type VisualAssertion struct {
	AfterStep   int      `json:"after_step"`
	Baseline    string   `json:"baseline"`
	Threshold   float64  `json:"threshold"`
	IgnoreRects []string `json:"ignore_rects,omitempty"`
}

type FinalStatusRules struct {
	Pass                    string `json:"pass"`
	PreconditionUnsatisfied string `json:"precondition_unsatisfied"`
	Bug                     string `json:"bug"`
}

// ImportResult is returned by an importer and is suitable for showing in a
// preview before the project is changed.
type ImportResult struct {
	Source   CaseSource `json:"source"`
	Cases    []Case     `json:"cases"`
	Warnings []string   `json:"warnings,omitempty"`
}

// RunManifest is the durable hand-off object for the SpecX queue adapter.
// Creating it is safe; the adapter starts device execution only after the
// formal Skill session and queue checks pass.
type RunManifest struct {
	RunID       string            `json:"run_id"`
	ProjectID   string            `json:"project_id"`
	CaseIDs     []string          `json:"case_ids"`
	Platforms   []Platform        `json:"platforms"`
	SourcePaths []string          `json:"source_paths"`
	CreatedAt   time.Time         `json:"created_at"`
	StartedAt   *time.Time        `json:"started_at,omitempty"`
	Status      string            `json:"status"`
	SkillRoot   string            `json:"skill_root,omitempty"`
	RunRoots    map[string]string `json:"run_roots,omitempty"`
	WorkerIDs   map[string]string `json:"worker_ids,omitempty"`
}
