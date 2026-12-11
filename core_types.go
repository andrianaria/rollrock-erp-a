package main

import "encoding/json"

type Actor struct {
	ID         string `json:"id"`
	Role       string `json:"role"`
	LocationID string `json:"locationId"`
}

type Command struct {
	RequestID       string          `json:"requestId"`
	Action          string          `json:"action"`
	ExpectedVersion uint64          `json:"expectedVersion,omitempty"`
	Payload         json.RawMessage `json:"payload"`
}

type Result struct {
	Revision uint64 `json:"revision"`
	EntityID string `json:"entityId"`
	Replay   bool   `json:"replay"`
	Message  string `json:"message"`
}

type DomainError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e DomainError) Error() string { return e.Message }

type Location struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Active  bool   `json:"active"`
	Version uint64 `json:"version"`
}

type Product struct {
	ID           string `json:"id"`
	SKU          string `json:"sku"`
	Name         string `json:"name"`
	Unit         string `json:"unit"`
	Price        int64  `json:"price"`
	Cost         int64  `json:"cost"`
	ReorderPoint int64  `json:"reorderPoint"`
	Active       bool   `json:"active"`
	Version      uint64 `json:"version"`
}

type Supplier struct {
	ID      string `json:"id"`
	Code    string `json:"code"`
	Name    string `json:"name"`
	Active  bool   `json:"active"`
	Version uint64 `json:"version"`
}

type PurchaseLine struct {
	ProductID string `json:"productId"`
	Quantity  int64  `json:"quantity"`
	Received  int64  `json:"received"`
	UnitPrice int64  `json:"unitPrice"`
}

type Purchase struct {
	ID         string         `json:"id"`
	Number     string         `json:"number"`
	SupplierID string         `json:"supplierId"`
	LocationID string         `json:"locationId"`
	Status     string         `json:"status"`
	Lines      []PurchaseLine `json:"lines"`
	Total      int64          `json:"total"`
	Version    uint64         `json:"version"`
	CreatedAt  string         `json:"createdAt"`
	UpdatedAt  string         `json:"updatedAt"`
}

type TransferLine struct {
	ProductID string `json:"productId"`
	Quantity  int64  `json:"quantity"`
	Received  int64  `json:"received"`
}

type Transfer struct {
	ID        string         `json:"id"`
	Number    string         `json:"number"`
	FromID    string         `json:"fromId"`
	ToID      string         `json:"toId"`
	Status    string         `json:"status"`
	Lines     []TransferLine `json:"lines"`
	Version   uint64         `json:"version"`
	CreatedAt string         `json:"createdAt"`
	UpdatedAt string         `json:"updatedAt"`
}

type SaleLine struct {
	ProductID    string `json:"productId"`
	Quantity     int64  `json:"quantity"`
	Returned     int64  `json:"returned"`
	UnitPrice    int64  `json:"unitPrice"`
	UnitDiscount int64  `json:"unitDiscount"`
	UnitCost     int64  `json:"unitCost"`
}

type Sale struct {
	ID            string     `json:"id"`
	Number        string     `json:"number"`
	LocationID    string     `json:"locationId"`
	ActorID       string     `json:"actorId"`
	Status        string     `json:"status"`
	PaymentMethod string     `json:"paymentMethod"`
	Lines         []SaleLine `json:"lines"`
	Total         int64      `json:"total"`
	Refunded      int64      `json:"refunded"`
	Version       uint64     `json:"version"`
	CreatedAt     string     `json:"createdAt"`
	UpdatedAt     string     `json:"updatedAt"`
}

type Balance struct {
	LocationID string `json:"locationId"`
	ProductID  string `json:"productId"`
	Quantity   int64  `json:"quantity"`
}

type Movement struct {
	ID         string `json:"id"`
	Sequence   uint64 `json:"sequence"`
	LocationID string `json:"locationId"`
	ProductID  string `json:"productId"`
	Quantity   int64  `json:"quantity"`
	Kind       string `json:"kind"`
	Reference  string `json:"reference"`
	ActorID    string `json:"actorId"`
	At         string `json:"at"`
}

type Audit struct {
	ID       string `json:"id"`
	Sequence uint64 `json:"sequence"`
	ActorID  string `json:"actorId"`
	Action   string `json:"action"`
	EntityID string `json:"entityId"`
	Summary  string `json:"summary"`
	At       string `json:"at"`
}

type Summary struct {
	SalesTotal        int64 `json:"salesTotal"`
	RefundTotal       int64 `json:"refundTotal"`
	PurchaseTotal     int64 `json:"purchaseTotal"`
	StockValue        int64 `json:"stockValue"`
	LowStockCount     int64 `json:"lowStockCount"`
	OpenPurchaseCount int64 `json:"openPurchaseCount"`
	InTransitQuantity int64 `json:"inTransitQuantity"`
}

type View struct {
	SupplyOrders    []SupplyOrder    `json:"supplyOrders"`
	SupplySources   []SupplySource   `json:"supplySources"`
	Recipes         []Recipe         `json:"recipes"`
	RecipeCosts     []RecipeCost     `json:"recipeCosts"`
	IngredientCosts []IngredientCost `json:"ingredientCosts"`
	Revision        uint64           `json:"revision"`
	Locations       []Location       `json:"locations"`
	Products        []Product        `json:"products"`
	Suppliers       []Supplier       `json:"suppliers"`
	Purchases       []Purchase       `json:"purchases"`
	Transfers       []Transfer       `json:"transfers"`
	Sales           []Sale           `json:"sales"`
	Balances        []Balance        `json:"balances"`
	Movements       []Movement       `json:"movements"`
	Audit           []Audit          `json:"audit"`
	Summary         Summary          `json:"summary"`
}
