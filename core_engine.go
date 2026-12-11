package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type requestRecord struct {
	ActorID     string `json:"actorId"`
	Fingerprint string `json:"fingerprint"`
	Result      Result `json:"result"`
}

type coreState struct {
	SupplyOrders    map[string]*SupplyOrder   `json:"supplyOrders,omitempty"`
	Recipes         map[string]*Recipe        `json:"recipes,omitempty"`
	IngredientCosts map[string]IngredientCost `json:"ingredientCosts,omitempty"`
	Revision        uint64                    `json:"revision"`
	NextID          uint64                    `json:"nextId"`
	Sequence        uint64                    `json:"sequence"`
	Locations       map[string]*Location      `json:"locations"`
	Products        map[string]*Product       `json:"products"`
	Suppliers       map[string]*Supplier      `json:"suppliers"`
	Purchases       map[string]*Purchase      `json:"purchases"`
	Transfers       map[string]*Transfer      `json:"transfers"`
	Sales           map[string]*Sale          `json:"sales"`
	Balances        map[string]int64          `json:"balances"`
	Movements       []Movement                `json:"movements"`
	Audit           []Audit                   `json:"audit"`
	AuditScopes     map[string][]string       `json:"auditScopes"`
	Requests        map[string]requestRecord  `json:"requests"`
}

func emptyCoreState() *coreState {
	return &coreState{
		SupplyOrders: map[string]*SupplyOrder{},
		Locations:    map[string]*Location{}, Products: map[string]*Product{},
		Suppliers: map[string]*Supplier{}, Purchases: map[string]*Purchase{},
		Transfers: map[string]*Transfer{}, Sales: map[string]*Sale{},
		Balances: map[string]int64{}, Movements: []Movement{}, Audit: []Audit{},
		AuditScopes: map[string][]string{}, Requests: map[string]requestRecord{},
	}
}

type Engine struct {
	mu      sync.Mutex
	state   *coreState
	store   *engineStore
	closed  bool
	failure error
}

func NewMemoryEngine() *Engine { return &Engine{state: emptyCoreState()} }

func (e *Engine) available() error {
	if e.closed || e.failure != nil {
		return domainError("unavailable", "The engine is closed or requires recovery after a storage error")
	}
	return nil
}

func decodePayload(raw json.RawMessage, target interface{}) error {
	if len(raw) == 0 {
		return domainError("validation", "A JSON payload is required")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return domainError("validation", "Payload fields or value types are invalid")
	}
	var extra interface{}
	if err := d.Decode(&extra); err != io.EOF {
		return domainError("validation", "Payload must contain one JSON object")
	}
	return nil
}

func commandFingerprint(actor Actor, c Command) (string, error) {
	var payload interface{}
	d := json.NewDecoder(bytes.NewReader(c.Payload))
	d.UseNumber()
	if err := d.Decode(&payload); err != nil || payload == nil {
		return "", domainError("validation", "Payload must be a JSON object")
	}
	if _, ok := payload.(map[string]interface{}); !ok {
		return "", domainError("validation", "Payload must be a JSON object")
	}
	var tail interface{}
	if d.Decode(&tail) != io.EOF {
		return "", domainError("validation", "Payload must contain one JSON object")
	}
	b, err := json.Marshal(struct {
		ActorID string
		Action  string
		Version uint64
		Payload interface{}
	}{actor.ID, c.Action, c.ExpectedVersion, payload})
	if err != nil {
		return "", domainError("validation", "Payload cannot be encoded")
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

var localCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$`)
var requestCode = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,119}$`)

func cleanText(v string, max int) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" || !utf8.ValidString(v) || utf8.RuneCountInString(v) > max {
		return "", domainError("validation", "A required text field is empty or too long")
	}
	for _, c := range v {
		if unicode.IsControl(c) {
			return "", domainError("validation", "Text fields cannot contain control characters")
		}
	}
	return v, nil
}

func normalizeCode(v string) (string, error) {
	v = strings.ToUpper(strings.TrimSpace(v))
	if !localCode.MatchString(v) {
		return "", domainError("validation", "Codes use 1–40 letters, digits, underscores or hyphens")
	}
	return v, nil
}

func authorize(s *coreState, a Actor, action string) error {
	if strings.TrimSpace(a.ID) == "" || len(a.ID) > 128 {
		return domainError("forbidden", "An authenticated local actor is required")
	}
	for _, character := range a.ID {
		if unicode.IsControl(character) {
			return domainError("forbidden", "Actor identifiers cannot contain control characters")
		}
	}
	switch a.Role {
	case "admin", "manager", "warehouse", "cashier", "viewer":
	default:
		return domainError("forbidden", "The actor role is not recognized")
	}
	if a.Role == "cashier" || (a.Role == "viewer" && a.LocationID != "") {
		l := s.Locations[a.LocationID]
		if l == nil || !l.Active || (a.Role == "cashier" && l.Kind != "store") {
			return domainError("forbidden", "This role requires an active permitted location")
		}
	}
	if action == "view" {
		return nil
	}
	if strings.HasPrefix(action, "recipe.") && a.Role != "admin" && a.Role != "manager" {
		return domainError("forbidden", "Recipe editing requires a manager or administrator")
	}
	if a.Role == "viewer" || (action == "demo.seed" && a.Role != "admin") {
		return domainError("forbidden", "This role cannot perform that action")
	}
	if a.Role == "cashier" {
		switch action {
		case "sale.post", "sale.return", "supply.create", "supply.receive", "supply.cancel":
			return nil
		default:
			return domainError("forbidden", "This action is outside cashier permissions")
		}
	}
	if a.Role == "warehouse" && (strings.HasPrefix(action, "sale.") || action == "demo.seed") {
		return domainError("forbidden", "Warehouse roles cannot post or refund sales")
	}
	return nil
}

func (e *Engine) Execute(a Actor, c Command) (Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.available(); err != nil {
		return Result{}, err
	}
	if err := authorize(e.state, a, c.Action); err != nil {
		return Result{}, err
	}
	if !requestCode.MatchString(c.RequestID) || len(c.Payload) > 256*1024 {
		return Result{}, domainError("validation", "A valid unique requestId and bounded payload are required")
	}
	fingerprint, err := commandFingerprint(a, c)
	if err != nil {
		return Result{}, err
	}
	if old, ok := e.state.Requests[c.RequestID]; ok {
		if old.ActorID != a.ID || old.Fingerprint != fingerprint {
			return Result{}, domainError("conflict", "requestId was already used with different content or actor")
		}
		// A retry does not restore privileges from an account's previous scope.
		if a.Role == "cashier" && strings.HasPrefix(c.Action, "supply.") {
			if err := checkSupplyReplay(e.state, a, old.Result.EntityID); err != nil {
				return Result{}, err
			}
		} else if a.Role == "cashier" {
			sale := e.state.Sales[old.Result.EntityID]
			if sale == nil || sale.LocationID != a.LocationID {
				return Result{}, domainError("forbidden", "The original sale is outside this account's current scope")
			}
		}
		r := old.Result
		r.Replay = true
		return r, nil
	}
	if e.state.Revision == math.MaxUint64 {
		return Result{}, domainError("unavailable", "Revision range exhausted")
	}
	encoded, err := json.Marshal(e.state)
	if err != nil {
		return Result{}, domainError("unavailable", "State cannot be copied")
	}
	next := emptyCoreState()
	if err := json.Unmarshal(encoded, next); err != nil {
		return Result{}, domainError("unavailable", "State cannot be copied")
	}
	at := time.Now().UTC().Format(time.RFC3339Nano)
	result, err := applyCommand(next, a, c, at)
	if err != nil {
		return Result{}, err
	}
	if err := validateBusinessState(next); err != nil {
		return Result{}, err
	}
	next.Revision++
	result.Revision = next.Revision
	next.Requests[c.RequestID] = requestRecord{a.ID, fingerprint, result}
	if e.store != nil {
		record := walRecord{Sequence: next.Revision, At: at, Actor: a, Command: c, Result: result}
		if err := e.store.append(record); err != nil {
			e.failure = err
			return Result{}, domainError("unavailable", "Storage commit is uncertain; restart to recover before retrying")
		}
	}
	e.state = next
	return result, nil
}

func (s *coreState) id(prefix string) string {
	s.NextID++
	return fmt.Sprintf("%s-%08d", prefix, s.NextID)
}

func checkVersion(want, have uint64) error {
	if want == 0 || want != have || have == math.MaxUint64 {
		return domainError("conflict", "The record changed; refresh and review its current version")
	}
	return nil
}

func (s *coreState) activeLocation(id string) (*Location, error) {
	l := s.Locations[id]
	if l == nil {
		return nil, domainError("not_found", "Location was not found")
	}
	if !l.Active {
		return nil, domainError("validation", "Location is inactive")
	}
	return l, nil
}

func (s *coreState) activeProduct(id string) (*Product, error) {
	p := s.Products[id]
	if p == nil {
		return nil, domainError("not_found", "Product was not found")
	}
	if !p.Active {
		return nil, domainError("validation", "Product is inactive")
	}
	return p, nil
}

func scopeFor(a Actor) string {
	if a.Role == "cashier" || a.Role == "viewer" {
		return a.LocationID
	}
	return ""
}

func checkScope(a Actor, location string) error {
	if scope := scopeFor(a); scope != "" && scope != location {
		return domainError("forbidden", "Location is outside this account's scope")
	}
	return nil
}

func (s *coreState) post(a Actor, postings []Posting, kind, reference, at string) error {
	if err := ApplyPostings(s.Balances, postings); err != nil {
		return err
	}
	for _, p := range postings {
		if p.Delta == 0 {
			continue
		}
		s.Sequence++
		s.Movements = append(s.Movements, Movement{s.id("movement"), s.Sequence, p.LocationID, p.ProductID, p.Delta, kind, reference, a.ID, at})
	}
	return nil
}

func (s *coreState) audit(a Actor, action, entity, message, at string, locations ...string) {
	s.Sequence++
	r := Audit{s.id("audit"), s.Sequence, a.ID, action, entity, message, at}
	s.Audit = append(s.Audit, r)
	s.AuditScopes[r.ID] = append([]string{}, locations...)
}
