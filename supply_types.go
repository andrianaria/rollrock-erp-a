package main

type SupplySource struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type SupplyLine struct {
	ProductID string `json:"productId"`
	Quantity  int64  `json:"quantity"`
	Received  int64  `json:"received"`
}

// A supply order records an outlet's request. Its linked transfer remains the
// authority for dispatched stock and receipts; approval does not reserve stock.
type SupplyOrder struct {
	ID           string       `json:"id"`
	Number       string       `json:"number"`
	SourceID     string       `json:"sourceId"`
	LocationID   string       `json:"locationId"`
	ActorID      string       `json:"actorId"`
	Status       string       `json:"status"`
	Lines        []SupplyLine `json:"lines"`
	TransferID   string       `json:"transferId"`
	Version      uint64       `json:"version"`
	Note         string       `json:"note"`
	CancelReason string       `json:"cancelReason"`
	CreatedAt    string       `json:"createdAt"`
	UpdatedAt    string       `json:"updatedAt"`
}
