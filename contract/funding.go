package contract

// FundingSource is independent of provider class and of the model's price.
// The same OpenRouter model may be reached by a personal or a starter key.
type FundingSource string

const (
	FundingPersonal  FundingSource = "personal_byok"
	FundingWorkspace FundingSource = "workspace_byok"
	FundingStarter   FundingSource = "starter"
	FundingManaged   FundingSource = "managed"
	FundingPrepaid   FundingSource = "prepaid"
	// FundingLocal is reserved for explicit, loopback-only local engines.
	FundingLocal FundingSource = "local"
)

func (s FundingSource) BYOK() bool {
	return s == FundingPersonal || s == FundingWorkspace
}

func (s FundingSource) Paid() bool {
	return s == FundingManaged || s == FundingPrepaid
}
