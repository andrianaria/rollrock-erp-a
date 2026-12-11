package main

import (
	"encoding/json"
	"strings"
)

func initializeSupplyState(s *coreState) {
	if s.SupplyOrders == nil {
		s.SupplyOrders = map[string]*SupplyOrder{}
	}
}

func supplyOperator(a Actor) bool {
	return a.Role == "admin" || a.Role == "manager" || a.Role == "warehouse"
}

func checkSupplyReplay(s *coreState, a Actor, id string) error {
	order := s.SupplyOrders[id]
	if order == nil {
		return domainError("not_found", "Outlet supply order was not found")
	}
	return checkScope(a, order.LocationID)
}

func guardSupplyTransferCommand(s *coreState, c Command) error {
	var envelope struct{ ID string }
	if json.Unmarshal(c.Payload, &envelope) != nil {
		return nil // The normal transfer decoder returns the validation error.
	}
	for _, order := range s.SupplyOrders {
		if order.TransferID != "" && order.TransferID == envelope.ID {
			return domainError("conflict", "This transfer belongs to an outlet supply order; use the supply workflow")
		}
	}
	return nil
}

func (s *coreState) applySupply(a Actor, c Command, at string) (outcome, error) {
	initializeSupplyState(s)
	if !supplyOperator(a) && a.Role != "cashier" {
		return outcome{}, domainError("forbidden", "This role cannot change outlet supply orders")
	}
	if c.Action == "supply.create" {
		return s.createSupply(a, c, at)
	}
	var p struct {
		ID     string         `json:"id"`
		Lines  []quantityLine `json:"lines"`
		Reason string         `json:"reason"`
	}
	// Each action has its own payload shape, so accidental fields are rejected.
	switch c.Action {
	case "supply.approve", "supply.dispatch":
		var simple struct {
			ID string `json:"id"`
		}
		if err := decodePayload(c.Payload, &simple); err != nil {
			return outcome{}, err
		}
		p.ID = simple.ID
	case "supply.receive":
		var receipt receiptPayload
		if err := decodePayload(c.Payload, &receipt); err != nil {
			return outcome{}, err
		}
		p.ID, p.Lines = receipt.ID, receipt.Lines
	case "supply.cancel":
		var cancel reasonPayload
		if err := decodePayload(c.Payload, &cancel); err != nil {
			return outcome{}, err
		}
		p.ID, p.Reason = cancel.ID, cancel.Reason
	default:
		return outcome{}, domainError("validation", "Unknown outlet supply action")
	}
	order := s.SupplyOrders[p.ID]
	if order == nil {
		return outcome{}, domainError("not_found", "Outlet supply order was not found")
	}
	if err := checkScope(a, order.LocationID); err != nil {
		return outcome{}, err
	}
	if err := checkVersion(c.ExpectedVersion, order.Version); err != nil {
		return outcome{}, err
	}
	if a.Role == "cashier" && (c.Action == "supply.approve" || c.Action == "supply.dispatch") {
		return outcome{}, domainError("forbidden", "Warehouse approval and dispatch require an operations role")
	}
	message := ""
	switch c.Action {
	case "supply.approve":
		if order.Status != "submitted" {
			return outcome{}, domainError("conflict", "Only a submitted supply order can be approved")
		}
		if _, err := s.activeLocation(order.SourceID); err != nil {
			return outcome{}, err
		}
		if _, err := s.activeLocation(order.LocationID); err != nil {
			return outcome{}, err
		}
		lines := make([]quantityLine, 0, len(order.Lines))
		for _, line := range order.Lines {
			lines = append(lines, quantityLine{line.ProductID, line.Quantity})
		}
		payload, err := json.Marshal(struct {
			FromID string         `json:"fromId"`
			ToID   string         `json:"toId"`
			Lines  []quantityLine `json:"lines"`
		}{order.SourceID, order.LocationID, lines})
		if err != nil {
			return outcome{}, err
		}
		transfer, err := s.apply(a, Command{Action: "transfer.create", Payload: payload}, at)
		if err != nil {
			return outcome{}, err
		}
		order.TransferID, order.Status = transfer.id, "approved"
		message = "Outlet supply approved; pick list prepared without reserving stock"
	case "supply.dispatch":
		if order.Status != "approved" {
			return outcome{}, domainError("conflict", "Approve the supply order before dispatch")
		}
		if err := s.supplyTransferAction(a, order, "transfer.dispatch", nil, "", at); err != nil {
			return outcome{}, err
		}
		order.Status = "dispatched"
		message = "Outlet supply dispatched into transit"
	case "supply.receive":
		if order.Status != "dispatched" && order.Status != "partial" {
			return outcome{}, domainError("conflict", "Only dispatched supply can be received")
		}
		if err := validLines(p.Lines); err != nil {
			return outcome{}, err
		}
		if err := s.supplyTransferAction(a, order, "transfer.receive", p.Lines, "", at); err != nil {
			return outcome{}, err
		}
		transfer := s.Transfers[order.TransferID]
		order.Status = transfer.Status
		for i, line := range transfer.Lines {
			order.Lines[i].Received = line.Received
		}
		message = "Outlet delivery received; remaining quantities stay in transit"
		if order.Status == "received" {
			message = "Outlet supply fully received"
		}
	case "supply.cancel":
		reason, err := cleanText(p.Reason, 200)
		if err != nil {
			return outcome{}, err
		}
		if order.Status == "cancelled" || order.Status == "received" {
			return outcome{}, domainError("conflict", "This supply order is already closed")
		}
		if a.Role == "cashier" && order.Status != "submitted" && order.Status != "approved" {
			return outcome{}, domainError("forbidden", "Ask warehouse operations to cancel and return in-transit stock")
		}
		if order.TransferID != "" {
			if err := s.supplyTransferAction(a, order, "transfer.cancel", nil, reason, at); err != nil {
				return outcome{}, err
			}
		}
		order.Status, order.CancelReason = "cancelled", reason
		message = "Outlet supply cancelled: " + reason
	}
	order.Version++
	order.UpdatedAt = at
	return completed(order.ID, message, order.SourceID, order.LocationID)
}

func (s *coreState) createSupply(a Actor, c Command, at string) (outcome, error) {
	var p struct {
		SourceID   string         `json:"sourceId"`
		LocationID string         `json:"locationId"`
		Lines      []quantityLine `json:"lines"`
		Note       string         `json:"note"`
	}
	if err := decodePayload(c.Payload, &p); err != nil {
		return outcome{}, err
	}
	if err := checkScope(a, p.LocationID); err != nil {
		return outcome{}, err
	}
	source, err := s.activeLocation(p.SourceID)
	if err != nil {
		return outcome{}, err
	}
	destination, err := s.activeLocation(p.LocationID)
	if err != nil {
		return outcome{}, err
	}
	if source.Kind != "warehouse" || destination.Kind != "store" {
		return outcome{}, domainError("validation", "Supply must be requested from a warehouse for a store")
	}
	if err := validLines(p.Lines); err != nil {
		return outcome{}, err
	}
	note := strings.TrimSpace(p.Note)
	if note != "" {
		note, err = cleanText(note, 200)
		if err != nil {
			return outcome{}, err
		}
	}
	lines := make([]SupplyLine, 0, len(p.Lines))
	for _, line := range p.Lines {
		if _, err := s.activeProduct(line.ProductID); err != nil {
			return outcome{}, err
		}
		if err := safeBusinessIntegers(line.Quantity); err != nil {
			return outcome{}, err
		}
		lines = append(lines, SupplyLine{ProductID: line.ProductID, Quantity: line.Quantity})
	}
	id := s.id("supply")
	s.SupplyOrders[id] = &SupplyOrder{
		ID: id, Number: strings.ToUpper(id), SourceID: p.SourceID, LocationID: p.LocationID,
		ActorID: a.ID, Status: "submitted", Lines: lines, Version: 1, Note: note,
		CreatedAt: at, UpdatedAt: at,
	}
	return completed(id, "Outlet supply request submitted", p.SourceID, p.LocationID)
}

func (s *coreState) supplyTransferAction(a Actor, order *SupplyOrder, action string, lines []quantityLine, reason, at string) error {
	transfer := s.Transfers[order.TransferID]
	if transfer == nil || transfer.FromID != order.SourceID || transfer.ToID != order.LocationID {
		return domainError("conflict", "The linked supply transfer is missing or inconsistent")
	}
	var payload interface{} = struct {
		ID string `json:"id"`
	}{transfer.ID}
	if action == "transfer.receive" {
		payload = receiptPayload{ID: transfer.ID, Lines: lines}
	} else if action == "transfer.cancel" {
		payload = reasonPayload{ID: transfer.ID, Reason: reason}
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = s.changeTransfer(a, Command{Action: action, Payload: encoded, ExpectedVersion: transfer.Version}, at)
	return err
}

func populateSupplyView(s *coreState, a Actor, v *View) {
	v.SupplySources = []SupplySource{}
	v.SupplyOrders = []SupplyOrder{}
	for _, id := range sortedIDs(s.Locations) {
		location := s.Locations[id]
		if location.Active && location.Kind == "warehouse" {
			v.SupplySources = append(v.SupplySources, SupplySource{location.ID, location.Code, location.Name})
		}
	}
	for _, id := range sortedIDs(s.SupplyOrders) {
		order := s.SupplyOrders[id]
		scope := scopeFor(a)
		if scope != "" && order.LocationID != scope && !(a.Role == "viewer" && order.SourceID == scope) {
			continue
		}
		copy := *order
		copy.Lines = append([]SupplyLine{}, order.Lines...)
		v.SupplyOrders = append(v.SupplyOrders, copy)
	}
}

func validateSupplyState(s *coreState) error {
	initializeSupplyState(s)
	linked := map[string]bool{}
	for id, order := range s.SupplyOrders {
		if order == nil || order.ID != id || order.Version == 0 || len(order.Lines) == 0 || len(order.Lines) > 200 {
			return domainError("validation", "Outlet supply record is incomplete")
		}
		source, destination := s.Locations[order.SourceID], s.Locations[order.LocationID]
		if source == nil || destination == nil || source.Kind != "warehouse" || destination.Kind != "store" {
			return domainError("validation", "Outlet supply references invalid locations")
		}
		seen := map[string]bool{}
		for _, line := range order.Lines {
			if s.Products[line.ProductID] == nil || seen[line.ProductID] || line.Quantity <= 0 || line.Received < 0 || line.Received > line.Quantity {
				return domainError("validation", "Outlet supply quantities are inconsistent")
			}
			seen[line.ProductID] = true
			if err := safeBusinessIntegers(line.Quantity, line.Received); err != nil {
				return err
			}
		}
		if order.TransferID == "" {
			if order.Status != "submitted" && order.Status != "cancelled" {
				return domainError("validation", "Outlet supply is missing its transfer")
			}
			for _, line := range order.Lines {
				if line.Received != 0 {
					return domainError("validation", "Undispatched supply cannot contain received stock")
				}
			}
			continue
		}
		transfer := s.Transfers[order.TransferID]
		if linked[order.TransferID] || transfer == nil || transfer.FromID != order.SourceID || transfer.ToID != order.LocationID || len(transfer.Lines) != len(order.Lines) {
			return domainError("validation", "Outlet supply transfer linkage is inconsistent")
		}
		linked[order.TransferID] = true
		status := transfer.Status
		if status == "draft" {
			status = "approved"
		}
		if order.Status != status {
			return domainError("validation", "Outlet supply and transfer statuses disagree")
		}
		for i, line := range order.Lines {
			other := transfer.Lines[i]
			if line.ProductID != other.ProductID || line.Quantity != other.Quantity || line.Received != other.Received {
				return domainError("validation", "Outlet supply and transfer quantities disagree")
			}
		}
	}
	return nil
}
