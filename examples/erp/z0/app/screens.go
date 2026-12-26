// Copyright 2026 Agentum Cloud, LLC
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"slices"

	"github.com/agentum-cloud/z0"
	"github.com/agentum-cloud/z0/contrib/identity"
	"github.com/agentum-cloud/z0/contrib/ui"
)

// Screens is z0 UI at /app, with the session of identity's sign-in, its sign-out and the page of the person's own account. It is given every resource
// of the app, for an edge of a module names identity's user; identity's own stand with core's in the group "System" of the menu.
func Screens(id *identity.Identity) (z0.Option, error) {
	u, err := ui.New(Schemas(id), slices.Concat(menu, lines, lists, marks, records, []ui.Option{
		ui.WithName("ERP"), ui.WithSystem(id.Resources()...), ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account")})...)
	if err != nil {
		return nil, err
	}
	return u.Plugin(), nil
}

// menu is the menu by what a person comes to do, whichever module has the resource: what is opened every day stands in its section, and what is looked up now and
// then in an entry of it that opens. "Agents" has an icon of its own, so it is an entry that opens and no section.
var menu = []ui.Option{
	ui.Menu("Sales", "quote", "sales_order", "customer", "lead", "Contracts", "shipment", "Shop", "Lead routing"),
	ui.Submenu("Contracts", "contract", "signature_request"), ui.MenuIcon("Contracts", "signature"),
	ui.Submenu("Shop", "payment_intent", "shop_account"), ui.MenuIcon("Shop", "store"),
	ui.Submenu("Lead routing", "sales_rep", "free_mail_domain"), ui.MenuIcon("Lead routing", "route"),
	ui.Menu("Money", "invoice", "Payments", "Accounting", "Connections"),
	ui.Submenu("Payments", "payment", "payment_run", "credit_note"), ui.MenuIcon("Payments", "banknote"),
	ui.Submenu("Accounting", "journal_entry", "account", "fiscal_period", "close_task", "fx_rate", "number_series"), ui.MenuIcon("Accounting", "book-open"),
	ui.Submenu("Connections", "bank_connection", "party_connection"), ui.MenuIcon("Connections", "plug"),
	ui.Menu("Purchasing", "requisition", "purchase_order", "receipt", "vendor_bill", "vendor"),
	ui.Menu("Stock", "product", "stock_level", "stock_move", "reservation", "reorder"),
	ui.Menu("People", "employee", "department", "onboarding_task", "Access", "Payroll"),
	ui.Submenu("Access", "access_request", "membership", "group_member", "staff_member"), ui.MenuIcon("Access", "key-round"),
	ui.Submenu("Payroll", "payroll_run", "payslip", "payroll_profile"), ui.MenuIcon("Payroll", "wallet"),
	ui.Menu("Support", "ticket", "it_ticket", "workspace", "notification"),
	ui.Menu("Agents", "agent_task", "outbound_message", "agent_notice", "agent_profile"), ui.MenuIcon("Agents", "bot"),
}

// lines are the parts of a document. Nobody looks for one by itself: a document leads to its own.
var lines = []ui.Option{
	ui.Resource("quote_line", ui.Hidden(), ui.Columns("product_id", "qty", "unit_price", "quote_id")),
	ui.Resource("sales_order_line", ui.Hidden(), ui.Columns("product_id", "qty", "unit_price", "sales_order_id")),
	ui.Resource("requisition_line", ui.Hidden(), ui.Columns("product_id", "qty", "unit_price", "requisition_id")),
	ui.Resource("purchase_order_line", ui.Hidden(), ui.Columns("product_id", "qty", "unit_price", "billed_qty", "billed_price", "vendor_bill_id"), ui.Groups(
		ui.Group("Ordered", "product_id", "qty", "unit_price", "purchase_order_id"),
		ui.Group("Billed", "vendor_bill_id", "billed_qty", "billed_price", "billed_amount"))),
	ui.Resource("vendor_bill_line", ui.Hidden(), ui.Columns("description", "qty", "unit_price", "amount", "vendor_bill_id")),
	ui.Resource("invoice_line", ui.Hidden(), ui.Columns("description", "qty", "unit_price", "amount", "invoice_id")),
	ui.Resource("journal_line", ui.Hidden(), ui.Columns("account_id", "debit", "credit", "journal_entry_id")),
}

// lists are the columns by which a person finds a row, of the resources whose records have no name of their own, or are looked for by something else than
// what the list has first by itself. A list whose readers may not list the users, or the customers, does not begin with one.
var lists = []ui.Option{
	ui.Resource("sales_order", ui.Icon("shopping-cart"), ui.Tones("status", map[string]string{"placed": "info", "paid": "success", "completed": "success", "cancelled": "danger"}), ui.Columns("created_at", "customer_id", "total", "status")),
	ui.Resource("shipment", ui.Icon("truck"), ui.Tones("status", map[string]string{"pending": "warning", "sent": "info", "delivered": "success"}), ui.Columns("sales_order_id", "status", "ref", "created_at")),
	ui.Resource("signature_request", ui.Tones("status", map[string]string{"pending": "warning", "sent": "info", "signed": "success"}), ui.Columns("contract_id", "status", "ref", "created_at")),
	ui.Resource("shop_account", ui.Columns("created_at", "customer_id", "shopper")),
	ui.Resource("requisition", ui.Icon("clipboard-list"), ui.Tones("status", map[string]string{"submitted": "warning", "approved": "info", "ordered": "success"}), ui.Columns("vendor_id", "status", "created_at")),
	ui.Resource("purchase_order", ui.Icon("shopping-bag"), ui.Tones("status", map[string]string{"open": "info", "matched": "success"}), ui.Columns("vendor_id", "status", "requisition_id", "created_at")),
	ui.Resource("receipt", ui.Icon("package-check"), ui.Columns("purchase_order_line_id", "qty", "created_at")),
	ui.Resource("stock_level", ui.Icon("warehouse"), ui.Columns("product_id", "on_hand", "reorder_point", "reorder_qty", "updated_at")),
	ui.Resource("stock_move", ui.Icon("arrow-left-right"), ui.Columns("product_id", "qty", "created_at")),
	ui.Resource("reservation", ui.Icon("bookmark"), ui.Columns("product_id", "qty", "sales_order_id", "created_at")),
	ui.Resource("reorder", ui.Icon("repeat"), ui.Columns("stock_level_id", "qty", "created_at")),
	ui.Resource("credit_note", ui.Columns("number", "invoice_id", "amount", "issued_on")),
	ui.Resource("payment_run", ui.Tones("status", map[string]string{"submitted": "warning", "approved": "success"}), ui.Columns("created_at", "status")),
	ui.Resource("payment", ui.Tones("status", map[string]string{"released": "info", "sent": "success"}), ui.Columns("vendor_bill_id", "amount", "status", "payment_run_id", "bank_ref")),
	ui.Resource("journal_entry", ui.Columns("posting_date", "memo", "invoice_id", "credit_note_id")),
	ui.Resource("account", ui.Columns("code", "name", "kind")),
	ui.Resource("close_task", ui.Tones("status", map[string]string{"done": "success"}), ui.Columns("name", "fiscal_period_id", "status")),
	ui.Resource("fx_rate", ui.Columns("currency", "rate", "fiscal_period_id")),
	ui.Resource("payroll_run", ui.Tones("status", map[string]string{"computed": "warning", "approved": "info", "released": "info", "sent": "success"}), ui.Columns("period", "status", "bank_ref", "created_at")),
	ui.Resource("payslip", ui.Columns("payroll_profile_id", "payroll_run_id", "gross", "tax", "net")),
	ui.Resource("access_request", ui.Tones("status", map[string]string{"new": "warning", "approved": "success", "rejected": "danger"}), ui.Columns("team", "user_id", "ends_at", "status", "created_at")),
	ui.Resource("membership", ui.Columns("team", "user_id", "status", "created_at")),
	ui.Resource("group_member", ui.Columns("team", "user_id", "enrol_due_at")),
	ui.Resource("staff_member", ui.Columns("created_at", "user_id")),
	ui.Resource("notification", ui.Icon("bell"), ui.Columns("text", "user_id", "employee_id", "created_at")),
	ui.Resource("agent_task", ui.Tones("status", map[string]string{"proposed": "warning", "accepted": "success", "rejected": "danger"}), ui.Columns("ticket_id", "proposal_category", "confidence", "status")),
	ui.Resource("agent_notice", ui.Columns("text", "agent_profile_id", "created_at")),
	ui.Resource("outbound_message", ui.Columns("template", "lead_id", "status", "created_at")),
}

// marks are the icons and the tones of the resources of which nothing else is said.
var marks = []ui.Option{
	ui.Resource("department", ui.Icon("building-2")),
	ui.Resource("it_ticket", ui.Icon("laptop")),
	ui.Resource("onboarding_task", ui.Icon("list-checks"), ui.Tones("status", map[string]string{"done": "success", "late": "danger"})),
	ui.Resource("quote", ui.Icon("file-text"), ui.Tones("status", map[string]string{"submitted": "warning", "approved": "success", "rejected": "danger"})),
	ui.Resource("vendor", ui.Icon("factory"), ui.Tones("status", map[string]string{"approved": "success"})),
	ui.Resource("workspace", ui.Icon("layout-grid")),
}

// records are the sections of the records with many fields, and of their forms.
var records = []ui.Option{
	ui.Resource("contract", ui.Tones("status", map[string]string{"submitted": "warning", "approved": "info", "signed": "success"}), ui.Tones("renewal", map[string]string{"due": "warning"}), ui.Columns("subject", "customer_id", "value", "ends_at", "status", "renewal"), ui.Groups(
		ui.Group("Agreement", "subject", "customer_id", "value", "non_standard"),
		ui.Group("Term", "ends_at", "renewal", "status"))),
	ui.Resource("customer", ui.Icon("users"), ui.Columns("name", "code", "tier", "email", "payment_terms"), ui.Groups(
		ui.Group("Who they are", "name", "code", "email"),
		ui.Group("Terms", "tier", "payment_terms"))),
	ui.Resource("lead", ui.Icon("target"), ui.Tones("status", map[string]string{"new": "info", "qualified": "success"}), ui.Columns("name", "status", "segment", "score", "sales_rep_id", "follow_up_at"), ui.Groups(
		ui.Group("Who they are", "name", "email", "email_domain"),
		ui.Group("What they told us", "company_size", "budget_k"),
		ui.Group("Follow-up", "status", "sales_rep_id", "follow_up_at", "segment", "score"))),
	ui.Resource("payment_intent", ui.Tones("status", map[string]string{"pending": "warning", "sent": "info", "captured": "success", "expired": "danger"}), ui.Columns("sales_order_id", "amount", "status", "expires_at", "ref"), ui.Groups(
		ui.Group("Payment", "sales_order_id", "amount", "status"),
		ui.Group("At the gateway", "ref", "expires_at"))),
	ui.Resource("vendor_bill", ui.Icon("file-input"), ui.Tones("status", map[string]string{"approved": "info", "scheduled": "info", "paid": "success"}), ui.Tones("due", map[string]string{"yes": "warning"}), ui.Columns("reference", "vendor_id", "amount", "due_at", "status"), ui.Groups(
		ui.Group("Bill", "reference", "vendor_id", "amount"),
		ui.Group("Payment", "due_at", "due", "status"))),
	ui.Resource("product", ui.Icon("package"), ui.Columns("name", "sku", "price", "vendor_id", "active")),
	ui.Resource("invoice", ui.Icon("receipt-text"), ui.Tones("status", map[string]string{"issued": "info", "paid": "success", "cancelled": "danger"}), ui.Columns("number", "customer_id", "total", "status", "due_at"), ui.Groups(
		ui.Group("Invoice", "customer_id", "number", "issued_on", "total"),
		ui.Group("Payment", "due_at", "status", "dunning_level"))),
	ui.Resource("fiscal_period", ui.Tones("status", map[string]string{"open": "info", "closing": "warning"}), ui.Columns("code", "status", "starts_on", "ends_on", "close_from"), ui.Groups(
		ui.Group("Period", "code", "starts_on", "ends_on"),
		ui.Group("Close", "close_from", "status"))),
	ui.Resource("employee", ui.Icon("id-card"), ui.Tones("status", map[string]string{"offer": "info", "hired": "success", "leaving": "warning"}), ui.Columns("name", "department_id", "status", "starts_on", "leaves_at", "email"), ui.Groups(
		ui.Group("Person", "name", "email"),
		ui.Group("Employment", "department_id", "starts_on", "leaves_at", "status"),
		ui.Group("Sign-in", "user_id", "invitation_id"))),
	ui.Resource("ticket", ui.Icon("headset"), ui.Tones("status", map[string]string{"new": "info", "replied": "success", "escalated": "danger"}), ui.Tones("priority", map[string]string{"p1": "danger", "p2": "warning"}), ui.Columns("subject", "customer_id", "priority", "status", "category", "respond_due_at"), ui.Groups(
		ui.Group("Request", "subject", "customer_id", "customer_tier"),
		ui.Group("Answer", "respond_due_at", "priority", "category", "status"))),
	ui.Resource("agent_profile", ui.Tones("status", map[string]string{"active": "success", "suspended": "danger"}), ui.Columns("created_at", "user_id", "status", "mode", "daily_cap"), ui.Groups(
		ui.Group("Agent", "user_id", "sponsor_id", "status"),
		ui.Group("Messages", "mode", "daily_cap"),
		ui.Group("Payments", "pay_envelope", "pay_budget"))),
}
