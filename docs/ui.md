# z0 UI

`contrib/ui` gives an application screens for its people at `/app`, with no React to write: it is a module you add, and an application without it has only the
API. It is new and not finished ([stability](stability.md): Experimental).

| There is | There is not yet |
|---|---|
| a menu of the lists this person may open, the application's own, and for whoever runs the application those of z0 and the modules in one group, "System" | a group of the menu for a page of your own |
| the sections and the icons of the menu, the columns of a list, the colours of its words and the sections of a record and its form, said in Go ([below](#what-you-say-in-go)) | the lines of a document in its form, another input for a field |
| [a page of your own](#a-page-of-your-own), written in React with z0's own list, form and actions | a part of your own in the middle of one of z0's screens, or one of them replaced |
| the list of a resource with its search, filters, order and columns ([below](#the-list)), and each record; a field the person may not see is not there | a filter kept under a name, a choice of columns that outlives the visit, choosing several rows |
| the actions of a record, its delete, restore and erase, from the record and from its row ([below](#a-record-and-its-actions)) | starting a flow by hand |
| five rules to choose from for a new resource, the rules as a table, whose lines are made and changed in it, what a new version changes, asking for the approval of a second person and giving it ([below](#rules-and-approvals)) | asking for the approval of a new record or of an edit |
| a form for a new record, for an edit and for what an action takes ([below](#the-forms)) | several records in one form (the lines of an order), a new customer from within the form of an order, opening a file |
| light and dark, a theme stored as data, Inter hosted by the application | another font of your choice, a screen to edit the theme |
| a desk and a phone, the keyboard, words for each thing that can go wrong | |
| the sign-in and the sign-out of `contrib/identity`, or a session of your own ([below](#the-pages)) | a page to sign up, to get back in after a forgotten password, or to manage one's account |

Every resource of the menu that is in no group has the same icon, and every page of your own another. The words of the screens are English.

The rest of this page has eight parts: [what you say in Go](#what-you-say-in-go), [the list](#the-list), [a record and its actions](#a-record-and-its-actions), [rules and approvals](#rules-and-approvals), [the forms](#the-forms), [a page of your own](#a-page-of-your-own), the theme, which is data, and [the pages](#the-pages).

## What you say in Go

An application that says nothing has every screen: they are drawn from the documents of the API. When it has thirty lists it reads like a list of tables, and then you say what belongs together, with options of `ui.New`:

```go
u, err := ui.New(schema.All, ui.WithSession(id.Session()),
	ui.Menu("Sales", "quote", "sales_order", "customer"),
	ui.Menu("Money", "invoice", "Payments"),
	ui.Submenu("Payments", "payment", "payment_run"), ui.MenuIcon("Payments", "banknote"),
	ui.Resource("invoice", ui.Icon("receipt-text")),
	ui.Resource("quote", ui.Icon("file-text"),
		ui.Tones("status", map[string]string{"approved": "success", "rejected": "danger"}),
		ui.CreateWords("Write the quote", "{name} is ready to be sent."),
		ui.Columns("subject", "customer_id", "status", "created_at"),
		ui.Groups(
			ui.Group("Offer", "subject", "customer_id"),
			ui.Group("Price", "discount_pct"))),
	ui.Resource("quote_line", ui.Hidden()))
```

| Option | What it says | Without it |
|---|---|---|
| `ui.Menu(label, names...)` | a group of the menu, given once for each: a section under a heading. A name is a resource or the label of a `Submenu`. The groups stand in the order they are given in, behind [the pages of your own](#a-page-of-your-own), then the resources that are in none, then "System". A section is open until the person closes it, and is the next time as they left it (the cookie `z0_menu`, which holds places and no names) | one list, in the order of the paths |
| `ui.Submenu(label, resources...)` | an entry of a `Menu` that opens, for what is looked up now and then. It is closed until the person opens it or the page is in it. There is none in another: a menu has a heading, an entry and what is under it, and no more | every resource an entry |
| `ui.MenuIcon(label, icon)` | the icon of a `Submenu`. A `Menu` that has one is no section: it is an entry that opens, and holds resources alone | the label alone; its first letters where the menu is folded |
| `ui.Icon(name)`, and `ui.PageIcon(name)` for a page of your own | the icon of a resource: any of [Lucide's](https://lucide.dev/icons), by its name there. The page of a person gets the drawings of what is in their menu, and no other | a dot before the name, in line with the icons of the others; its first letters where the menu is folded. An icon is never guessed |
| `ui.Tones(field, tones)` | the colour of the words of an Enum, in the list and on the record: `neutral`, `info`, `success`, `warning` or `danger`, which are colours of the theme | neutral. The word is always there: a colour never says it alone |
| `ui.Columns(members...)` | the columns of the list, in this order; the first is the link to the record. [More](#the-columns-of-a-list) | the field with `Title()`, the records it names, then the others, six at most, and when it was changed |
| `ui.Groups(ui.Group(label, members...)...)` | the sections of the record, which are those of its form. What is in none stands in the last, "Other": a field that you add later is seen without a change here | one section |
| `ui.Folded(label, fields...)`, in `ui.Groups` in place of a `ui.Group` | a section that a form shows closed, for what most people leave as it is. It is open as soon as something in it is wrong, was typed before or was changed by somebody else | every section is open |
| `ui.Begins(field, value)` | what the form of a new record holds in the field at first: the person sees it, may change it, and sends it. The API knows nothing of it | the `Default` of the schema, or nothing |
| `ui.Called(list, one)` | the words people have for a resource, where those of its schema are not yours to change: the title of its list, in the menu and of its rule too, and one record of it ("New team") | those of the schema |
| `ui.CreateWords(button, done)` | the button that makes one, and what is said once it is there, with `{name}` where the record is named: "Send the invitation", "{name} is invited. The mail is on its way." | "Create", and "… is created" |
| `ui.InEveryMenu(names...)` | what of the group "System" stands in the menu of whoever may list it. [More](#who-has-the-group-system) | the group is for those who may read the rules |
| `ui.Hidden()` | no entry in the menu, for what is read on the page of another record, such as the lines of an order | an entry |

A resource is named as in the API (`purchase_order`), a member as in the documents (`total`; the edge `customer` is `customer_id`); a list has `created_at` and `updated_at` besides.

- **`ui.New` checks every name** and says all that is wrong in one error, with the nearest name there is: `Resource("quote"): Columns: it has no member "customer"; the nearest name is "customer_id"`.
- Beside Lucide's names an icon may be `agent`, `cart`, `chart`, `document`, `money`, `people`, `support` or `tool`.
- A `Secret()` field is no column, because no document shows it; it may be in a group, for a form asks for it.
- `examples/erp` is an application that says this for 58 resources (`z0/app/screens.go`), and `examples/identity` one that says nothing.

**This is presentation and no permission.** Hidden is not forbidden: the page of a hidden resource opens for whoever the rules let read it, links lead to it, and the menu marks the entry they came from.

- A field that a person may not see is no column and in no section for them. A group of the menu, a submenu or a section with nothing in it is not there, nor is its label or its icon in their page.
- A person who may not list a resource is told nothing of what you say of it: neither its columns nor the labels of its groups are in their page.
- **A label is never a place for a secret.** Whoever may list the resource finds in the source of the page the name of every member and the label of every group you gave, one that is masked too, as the API description names every field.

### The columns of a list

- **The first is the link to the record, whatever it is.** An order with no name of its own may begin with its customer, where those who read the orders may list the customers too.
  Where a row has nothing there, or a record the person may not see, the link says the next record or text of the row, else what the record's own page is called.
- Where there is less room the last are left out; the menu "Columns" has them all. On a phone, which has no such menu, a record is its name and the next three.

### What a person finds in the menu

**In the menu a person finds:**

- "Search" at the top, and ⌘K or Ctrl K anywhere but in a field somebody types in: it goes to a page of their menu by any part of its name, with or without its accents. It searches no records, and says so to whoever finds nothing;
- "Approvals" first, for whoever may list them, with the number of the requests that wait for this person, by the rule by which [the page of the approvals](#rules-and-approvals) puts them in order.
  It counts to 20, and says nothing when it cannot be read. It costs one read of the open requests in a minute, and three more or so where there are any;
- what is in no group under a line of its own;
- the entry they are on with a bar, bold; when what it is in is closed, that has the bar;
- "System" at the foot, with the number of the rules that have a newer version which is not in force, and "Rules" in it with the same; its list fades out while there is more to scroll to;
- folded to its icons, what is under an entry in a panel beside it;
- on a phone the menu in a sheet, which a button and the back button close.

**The person's own choice of columns** is before yours for as long as the page is open, and "Back to the default" in the menu "Columns" goes back to yours.

The columns and the groups are those of the list, the record and the form on [a page of your own](#a-page-of-your-own) too.

What a list, a record and a field are called is said in the schema: the resource's method `Comment() string` is the title of its list (`"IT tickets"`), and `Label` the words of a field. A word that the title has in capitals has them for one record too: "New IT ticket".

## The list

Every list has the tools its resource declares, with no code of the page's own. The page reads them from the `search` control of the list ([hypermedia.md](hypermedia.md#61-search)), so what you declare in the schema is what a person gets:

| In the schema | In the list |
|---|---|
| `Search()` on a text field | the search box, which finds any part of the text and says which field it searches; with several such fields, a choice |
| `Filter()` on an Enum | a filter of which any number of words is ticked |
| an edge (`z0.To`) | a filter that finds the records it may name. Give the target's `Title()` field `Search()`, and they are found by their name; without it they are paged |
| `Filter()` on an Int or a Decimal, a Time or a Date | a range; for days a calendar, today, the last 7 and the last 30 |
| `Filter()` on a Bool; `Optional()` with any `Filter()` | yes and no; empty and not empty |
| `Sort()` | the header of the column sorts, down, up and off |
| `Title()` | the first column, which is the link to the record |

The three most useful filters stand over the list (words first, then records, then days), and the others are under "Add filter".

- **On a phone** they are in a sheet with the order, and a record is its name with the next three things and their words. What was changed in the sheet is one step of the history: the back button closes the sheet and leaves the filters.
- **On a small tablet** the menu begins folded, so that there is room for a table; folded, each list has its icon, or the first letters of its name.

**An empty list has the button that makes a record** for whoever the API offers it to; anybody else finds no button, and nothing that speaks of one. A list that a filter has emptied says so, and offers to take the filters away.

**A list opens with the newest record first**, and says so over its rows. The API itself gives the oldest first when no order is asked: the page asks for `-created_at` in the call, by which every resource can be sorted, and leaves it out of the address.
Any other order is in the address, the oldest first (`sort=created_at`) too.

**A filter of a field that a person may not see can mislead.** Where that matters, give the field no `Filter()`.

- A required field that no record of the first page shows is hidden from this person, so the list has no filter for it.
- Of an `Optional()` field the documents do not say whether it is hidden or empty, so the list still offers its filter. To a person who may not see the field every record is one without a value: "Empty" finds them all, a range finds nothing. No value is told that way.

**The address is the list.** The filters, the order and the page are in the address under the names of the API (`/app/orders?status_in=new,paid&sort=-updated_at`).
So a reload, a bookmark and a link sent to a colleague give the same list, as far as the colleague may read it.

- What the address asks and the list does not offer is left out, and the page says so.
- The days of a Time field are those of the person's own clock, written into the address as instants, so a colleague in another time zone reads the same records.
- Which columns a person has chosen is kept until the page is loaded again, and is not in the address.

**Pages are turned**, with "Next" and "Previous", and not added below: each page then has an address, and the page stays as light at the tenth as at the first. The API gives no total, so the list says which rows are shown and whether there are more.

**A list one comes back to from a record is as it was left**, at once, and is read again behind that: what has changed is drawn in its place, and a session that has ended leads to the login.

**A number is shown as the person writes one**, by the language of their browser: `1250000.00` is "1,250,000.00" for one and "1.250.000,00" for another, with every digit the API gave, however many. A currency is not guessed.

- A `Decimal` is always marked in thousands, and an `Int` from five digits on, so that a year stays 2026; under each other in a list all are marked when one is.
- An `Int` that is the `Title()` of its record is a name and no amount, so the invoice 100234 is "100234".
- That is for reading alone. An input, the address and the exact list of what a request for approval changes hold the number as the API has it, and that is what is sent.

**A list keeps still while it is read.** The names of the records a row names are read after the rows, so each has one line and a column of a fixed share from the start; one that is longer is cut, with an arrow beside it that shows the whole.
The headers stay at the top of the window while the rows go by, where the table is as wide as the page.

**On paper** a list and a record are their words alone, without the menu, the buttons and the filters, dark on light in either mode, and a text that is cut on the screen is whole.

## A record and its actions

A record shows its fields, a link to each list the document names (the orders of a customer), and what this person may do to it now. What z0 stamps on every record (its id, its version, when it was made) is under "About this record", which is closed until it is opened.

The page draws no action of its own: it reads the `_controls` of the document ([hypermedia.md](hypermedia.md#6-controls)), so what you declare in the schema and allow in the permission table is what a person gets:

| In the schema | On the record, and in the `…` menu of its row |
|---|---|
| `Act("pay")` with no `Input` | a button "Pay" that runs at once |
| the same with `HighImpact()` | "Pay…", which asks first |
| an action with `Input` | "Return…", which asks for what it takes in a dialog, by the rules of [the forms](#the-forms) |
| nothing: every resource can be changed | "Edit", where the document has the control `patch`, or `update` and no `patch` |
| the delete, the restore and the erase every resource has | "Delete…" and "Erase…", which ask first, and "Restore" |

**Say `HighImpact()` of an action that ends something or takes it away**, such as a revoke or a cancel: it asks first, and it is never the one dark button, which is for the first action that runs at once. Where there is none, no button is dark.

The first two actions have buttons, those that run at once before those that ask; the others are in a menu, and what takes the record away is the last of it. On a phone they stand at the foot of the window. A row has the same actions, all in its menu.

**A question names the record and says what will happen**, and its first button does nothing. It says it in your words, the `Comment` of the action: `Act("return").HighImpact().Comment("The customer is told, and the goods go back.")`.
Without one the document says only that the action is high impact and which field it changes, so the page can say no more.

- **The button that does it** is pale and takes no press for the first half second: the question opens under the finger that asked for it, and a double tap would answer it unread. A key that is held down presses once.
- **While an action runs** its button says so and takes no second press. Nothing is said to be done before the service says it.
- **On a phone that line has room of its own**, over the buttons at the foot, and lies over nothing. Whatever opens, a menu or a question, is over it.
- **Then a line at the foot says it**, with "Restore" when the answer offers it (that one stays until the person puts it away, or deletes another), and the record is drawn from the answer. The answer about one record waits while the question about another is open.
- A row that was changed keeps its place until the list is read again, one that no longer fits the filter and one that was deleted too.

**A restore is no undo.** A delete takes the records with it that name this one by an edge with `Cascade()`, and a restore does not bring them back ([schema.md](schema.md)).
The document names the lists of a record and not whether its records go with it, so where it names one the question says that they may.

**A refused step is explained** where the person looks for its button. A deny row gives its title as the reason, or its key in words. Where no row allows the step, the page says "The rules do not let you approve this invoice now. If you need it, ask whoever runs the app."

- It is said of an action that moves a field (`Sets`), when the record is in a state that takes it, and in the form of an edit beside that field. The page says it even when another step is open or the person may approve other invoices. Whoever may read the rules has a link to the rule beside it.
- **A step whose reason the person may not see is not said**, nor is one that what they give decides: there is no button then, and no word ([policy-reference.md](policy-reference.md#the-steps-that-somebody-else-takes)).

**An action that was not done says why, and what to do next:**

| What happened | What the person reads |
|---|---|
| somebody changed the record first (412) | which fields are different, as they were and as they are, and the action again for the record as it is now; it is never sent by itself |
| the answer was lost, or came from something in between (503 `outcome_unknown`, no connection, a 502, a 408, any 4xx that is not z0's) | that nobody knows whether it was done, what the record is now, and "Try again", which sends the same request with the same `Idempotency-Key`: it is done once at most |
| the same, of an action that the route of a module serves, which takes no key ([plugins.md](plugins.md)) | that nobody knows, what the record is now, and that it may be done twice when it is asked for again. No button sends it again |
| other records name it (409 `referenced`) | that, with links to the lists they are in |
| a rule refuses it (403) | that they may not, whom to ask, and the title of the row, or its key in words: `needs-two-approvals` is "Needs two approvals", so name a deny row for what the person must do. Where no row allows a step, the reply names the step and the record as above. Whoever may read the rules has a link to the row, and where others can approve it, it says so |
| a Hook refuses it (422) | the text of the Hook |
| the session has ended, or is not enough (401) | that nothing was done, and the way to the login and back |
| somebody else has signed in from another tab (401 `another_person`, [below](#the-pages)) | that nothing was done, and a button that loads the page again as the one who is signed in now |

A token that lacks the scope of an action is still offered it by the documents, and is refused when it is pressed, with the name of the scope.
A sign-in with no scope of the catalogue is judged by the table alone ([policy.md](policy.md#scopes)), so this is seen only where your session limits the scopes of a person.

An action begins with a press and with nothing else: no address, no `#` and no step back runs one. The second press of a double click or a double tap goes to the control the first one was for, and to nothing that has come in its place.

### What happened to a record

With [`contrib/audit`](audit.md) the page of a record says who did what to it, and when, the newest first: "Approve · Lan, 27 Dec 2026, 14:02", and of an edit which fields changed, from what to what. It is there for whoever may list `/audits`, the owners at first.
Where [the trail keeps no value](audit.md#hidden-fields) of one side, as of what was there before somebody who may not read the record changed it, the line says "hidden": "Status: hidden → Approved".

What an agent did for somebody names the agent, "Lan, through the agent Claude", where the rules let the reader read its name, and else says "through an agent".
With the rule that `contrib/identity` brings, a key is shown to the person it was made for and to nobody else, not even an owner.
What a flow did names the flow and whoever began it: "The flow Follow-up, begun by you". Whoever may not see the flow reads "Something you may not see, begun by Bob".
Where nothing says that a program is an agent, as of an application that somebody signed in to, it is "through Claude", or "through a program" where the reader may not read its name.

The page of anybody else asks for nothing and does not say that there is a trail. A value stands there only when the page shows the person that field too, and a long text, a file or another record is said by the name of its field.

## Rules and approvals

The permission tables of the application are "Rules", in the group "System" of the menu, for whoever may read them (the owners, in core's first tables).
First stand those with a version that waits to be put in force, then those of the application's own resources, which its menu has outside "System", then "The rest of the app".

**A rule is read as a table.** Each line has its name, and four cells under it: who, whether they may, what, and when. What refuses stands first, then what needs somebody's yes, then what allows, and under the table the page says that everything else is refused.

| Cell | What it says |
|---|---|
| **Who** | "Everybody", "Owners", somebody by name, a flow, or the people in a list. Small under it how they come, "In person alone" or "Also through an AI", and whom it leaves out, "Except: the flow Late invoices" |
| **May they?** | "Allowed", "Refused", or "Needs a yes", with how many yeses it takes |
| **What** | the actions, or "Anything". To open and to list are one, "See", and to edit and to replace are one, "Edit". A line with one of the two alone says which. Small under it the fields, where the line does not give all of them |
| **When** | a card for each condition: "Amount > 1000", "Status before: New", "Not their own", which is of everybody who wrote it, or "Not made by them", which is of its maker alone. A number that may be missing is one card too, "Amount > 1000, or none". With no condition it says "Always" |

- **No line looks simpler than it is.** What no card says for certain is a card of its own, in the cell it belongs to, which is pressed to read the whole of it: "Any of 3", "None of 2" for a group, by its kind and how many it has, and "Advanced" for the rest, as a comparison of two fields.
- What needs a yes is each line that refuses until enough others have approved the [request](policy-reference.md#approvals) that a write cites, whoever wrote it and in whatever shape. One that no yes can lift, as "refused after a no", stands with the others that refuse.
- The order of the rows in a table of a permission does not matter, because a refusal wins. On a small screen the cells of a line stand under each other, each with its word.
- **What a version changes** is the line before and after, in the same cells. Each that says another thing is marked, and says "changed". Nothing is behind a press there, and where no cell tells what changes, the exact list is open.

**A condition is drawn as it is built**, everywhere alike: behind "Advanced", in a flow and a run, in a trial, in a table of values, in what a rule counts, and in a difference.

- **One condition is a field, a sign and a value**: "Amount > 500", "Owner of the app: yes". A group is a frame that says "All of these", "Any of these" or "None of these" over what it holds, and a group in it is a frame within.
- **The page makes no sentence of it.** What a line, a version or a request is *for* is what somebody wrote: the name of a line, the title and the description of a rule, and the reason of a version, of a request and of a vote. So give them words that a person can read.
- **A number that the rule works out** stands by its name, "warnings > 3", and under the line what it is: how it is worked out, of which list, and only which of them. Under the table it says what becomes of a line that cannot be answered.
- A field is called by its `Label`. One of another record has that before it: "This invoice · Maker", "Payroll profile · Gross". A reader of the screen hears the same names, signs and frames as are seen.
- A condition the page does not know is shown as it is written, and is never left out. A character that nobody sees (a mark of no width, a space of another kind) is written out by its number: "a⟨U+200B⟩b".
- What the save warned of is behind "Notes for whoever writes the next version". The rule works as it is written: nothing has to be done.

### Choosing who may use a resource

A resource with no rule in force is closed: nobody may use it, not even an owner. Whoever may write its rule, the owners in core's first tables, sees it in the menu all the same, "not open yet", and Rules lists what is closed before the rules there are, one with a version that waits first.
Anybody else is told by the page at its address that an owner has to choose, and their page names no closed resource.

**A rule in force may shut its owner out.** Whoever may write the rule is told which it is, on the page of the resource, and is led to the choice of another:

- the rule asks for something that the app has not any more, as after a release that took a field away: everybody is refused;
- the rule leaves this person out. The resource is not in their menu then.

**An owner chooses one of five rules**, each with what it does, and none is ticked. You may say on the next step what the rule is called and why it is so:

| The rule | Who signs in | An owner |
|---|---|---|
| Owners only | sees nothing | sees and changes all |
| Each their own | makes records, and sees, changes and deletes what they made | the same |
| Read all, change your own | reads all, the deleted ones too, and changes and deletes what they made | the same |
| Everybody reads, owners write | reads all, the deleted ones too | the same |
| Everybody together | reads all, the deleted ones too, makes and changes all | also deletes |

No line of a rule can [hide what was deleted](policy-reference.md#what-a-policy-does-not-do) from whoever reads the rest. "Every field" is but those that no answer shows anybody, such as a `Secret()` one. And under the two rules with "own" a person may bring back what an owner deleted of theirs.

- **"Everybody" and "an owner" may be the people in a list.** "Everybody" is whoever signs in, or only the people in a list; what an owner may do, the people in a list may do too.
  A list is a resource of yours with an edge to the user, such as a member of the staff, and an `Enum` of it may narrow it: "Position: Manager".
- **Each action of the resource is asked about**, and the closed answer is ticked: an owner takes it, and the record is not changed any more in the state it leads to. Under "Everybody together", where the resource keeps its [writers](policy-reference.md#separation-of-duties-the-writers-of-a-record), somebody who did not write the record may take it instead.
  An AI never takes one, whomever it works for. An application that a person signed in through is that person.
  But two people who both came through one application count as one writer: Cara does not approve there what Bob wrote there, for the application is among the [writers](policy-reference.md#separation-of-duties-the-writers-of-a-record).
- **What may still be changed after an action is all but the state**, which only an action leaves. A record may then hold another amount than the one that was approved.
- **"No, by nobody" is said to an action too that sets no state**: "grant a credit" is an edit by another name, an owner's too. An action that sets a state stays open, for it is a stage of the record's life, and the page names it with what it takes: "It is still possible to send (with “Sent on”)."
  A card in the state `active` to which an action adds points takes "Yes".
- **The parts of a record have a rule of their own**, as the lines of an order ([`Part()`](relations.md#a-part-of-a-whole)). It asks whether a line may still be changed once its order is approved, and "No" is ticked: nobody then adds, changes, deletes, restores or moves one.
  The page of the order says of each kind of part whether its rule keeps it. A rule of the lines that is older than the order's action, or than this page, does not: nothing but that page says so. What is a part of a part is not kept by a state of the first.
  Whoever may write lines and not read the order learns by the refusal that it is decided, if they know its id: so it is with [every refusal over a count](policy-reference.md#inputs-and-aggregates).
- **Nobody comes to that state by another road.** Where its field is no [`Strict()`](schema.md#a-field-that-only-an-action-changes-strict) one, the rule refuses a new record and an edit that writes the state by hand.
  An action that chooses its state itself, or that sets none and fills in a field which an edit may write too, cannot be kept so: then only the rules that let nobody else write are offered, and the page says why.
  An AI that works for an owner may still write it there, and the page says that in place of its promise.
- **Whoever approves what somebody else wrote changes nothing else in the same request.** An edit and the step in one `PATCH` is asked about as both, and the rule refuses the edit, an owner's too: who sends it is not among the writers yet.
- **Every line names its operations**, but the one of the owners. So an action that you add to the resource later is the owners' until a rule gives it to others.
- **The choice puts nothing in force.** It saves a version of the whole rule, as a program would, and leads to its page, which has the table of what was saved. "Put in force…" is there. Over a rule that is in force it is a whole new version: no line of the old one is kept in it.
- The page asks the [catalogue](policy-reference.md#a-ready-made-rule) which rules fit and what to ask.
  A version saved this way keeps the choice and its answers beside the whole table. The table alone decides.
  A version saved by an earlier page keeps its effect and loses the name of the choice. The page never guesses by the reason.

**Whoever may write the list lets people in**, and themselves first. So a list is offered only where the rule in force of that list says plainly that nobody but an owner may make a record of it, change it, bring it back or take an action with it.

- What the module that brings whoever signs in declares is no list, though a record of it may name them, as an OAuth client does: the page does not speak of it. So a module that has both the people and their teams has no list here.
- A list whose rule lets others write it is not offered, nor one that has no rule in force. Where a line depends on something else (a person by name, a flow, a module, another count) the page cannot tell, says so, and does not offer it either.
- An AI that works for an owner may write such a list, for it may do what its owner may. The page says that too.
- The rule of the list may change afterwards. So the page of a version that is not in force yet says who may write each list it leans on, counted or read by its ids, whoever wrote the version, and the page of a new rule for the list says which rules lean on it when the rule lets others write it.
- It reads the rules, and no code: what a plugin of yours writes by itself as a confirmed fact ([`Confirms`](policy-reference.md#a-fact-a-module-checked-itself)) asks no rule, and the page does not see it.

**A plugin that writes one of your resources as itself needs a line for that** ([a module's rows](policy-reference.md#a-modules-rows)), which none of the five has. So the app refuses to put one in force there, and says which line it misses. The page can say so before only where the rule in force has such a line.

**The five are for resources of your own.** What a module brings has its own rule. And they ask whether somebody is a person or an AI: in an application whose sign-in does not say so ([auth.md](auth.md#who-is-calling-the-kind)) they would let nobody in, and the page says that and offers what is left.

**Where none fits**, "have an AI write it" gives the words to copy, whose links are to the documents of the release that runs:

- the resource, and where it is written how a rule is saved;
- that it is a task of its own in the running app, for an AI that is [connected to it](mcp.md#an-ai-that-operates-an-application) even in the same conversation, only when asked separately;
- that it says so and stops where it is not connected or may not, and never asks for your password;
- that it stops before the rule is in force.

### How a rule is changed

A rule stands under the title of the list it is of, as the menu has it, and the page says the name that whoever wrote it gave it: an AI speaks of its rule by that.

"Choose another rule" on its page, as above; "Name and description" changes that name. "Edit the rule" changes its lines, as below.
An AI that is [connected to this app](mcp.md#an-ai-that-operates-an-application) may write a version too, "Bob may approve invoices up to 100", and you read it here. So may you [by hand](by-hand.md#3-change-a-rule-while-the-app-runs): [policy.md](policy.md) says what a rule is made of.
A module whose release changes the rule of its own resource saves one too, at the next start.

**A line is changed on the page of its rule.** "Edit the rule" stands on the page of a rule, and "Go on from this one" on that of a version that is not in force, for whoever may read the whole rule and write a version.
Press a line of the table, and it opens under its row. What is chosen in a cell takes the place of what that cell said, and of nothing else. The row above it says at once what the line says by now.

- **Who**: somebody by name, one or several, a [flow](flow.md), everybody, the owners, or the people in a list, as [above](#choosing-who-may-use-a-resource). Of a line that lets people in: in person alone, or also through an AI. "Except somebody" and "Except a flow" leave those out.
  A condition under "Advanced" that says who they are stays whomever you choose, and the page says so. A line with no name left in it is for nobody until you say for whom, and never for everybody.
  What was a flow's line, or refused, lets people in in person alone, until you press for an AI.
- **May they?**: allowed, refused, or only with somebody's yes. A refusal wins over every line that allows. A flow cannot ask for a yes, so the last is not offered for one.
- **What**: the actions, each a button that is on or off. A line that has one of "See" or "Edit" alone, as to open and not to list, stays so until you press for both.
  "Anything" takes in every action there is, and each that the app gets later. An action that a condition of the line cannot be read for takes no press, and the page says which condition that is.
- **Which fields**, of a line that allows: every field, or only those that are chosen. By that line nobody sees or changes a field that is left out.
- **When**: its cards, each with its boxes. Under them stands what the line can be given: their own, not their own, each field that is a state, each number, and **"Advanced…"**, the box of the conditions below.
  A state is the one before a step, and a number that the step itself is given, as the credit of a grant, is compared as it will be.
  Where a record may have no such number, a line that refuses or waits takes it too, and one that allows does not, unless you press otherwise.
- **The name of the line** is over its cells. Whoever is refused reads it, so a new line that refuses is not saved without one. It takes any language and 120 characters.
  The page gives a line no name. Where a line was changed and its name was not, it says "Look at the name", for the name may say what is so no more.
- **"Copy this line"** makes a second one behind it, with a key of its own. **"Take this line away"** is taken back by "Undo".
  Where another line was made with it, the page says so at the press and offers to take both: of a line that waits for a yes what it held back, which then goes with nobody's yes, and of a step the line that opens the record for it.

**"Add a line" puts an open line in the table.** It allows, and it is still to be said for whom and what. Nothing can be saved before it is.

- The first step you choose in it brings "In person alone" and, where the resource keeps its [writers](policy-reference.md#separation-of-duties-the-writers-of-a-record), "Not their own". Each goes by a press. Whoever may change an amount and then approve it has no limit. A line that was there gets nothing that you did not choose.
  "Not their own" cannot stand beside "See" or "Create", where nobody is told who wrote the record. The page then says that the step has no limit, and one press parts the two: the step, not their own, and a line beside it that sees the same records.
- Where other lines show some fields alone, the new one shows the same, until you press "Every field".
- **Whoever takes a step on a record has to see it.** Where the page finds no line that lets them, or cannot tell, it says so. **"Let them see these"**, with the conditions below it, makes a line for the same people, the same records and the fields that the line lists.
  The line that is open stays so.
  "Let them see other ones…" makes one of which the records are still to be said. Where a condition of the line cannot be asked of whoever only sees a record, as one on what the step is given, that is the only press.
- A line that nobody has given a name is "Line 3", by where it stands, and a key that is made of words is read as words. One that refuses or asks for a yes needs a name before the save, for whoever is refused reads it.

**"Needs a yes"** makes a line that refuses until enough others have said yes. It lets nobody in by itself: another line has to allow the step.
Where the page finds none, or cannot tell, one press makes it, "Let them: Approve, with a yes": for the same people, with the same conditions, in person and not of their own. The line that waits holds all of it, so nobody does any of it without a yes.

- You say how many have to say yes. Of whoever asked none ever counts, nor of their AI. Of whoever wrote the record and of an AI none counts unless you say so. A no does not hold it back: what counts is the number of yeses.
- The yes may be of the people in a list alone. Until a list is chosen the line is not finished and nothing is saved.
  The page of the record then does not offer to ask for it, for [the app does not tell](policy-reference.md#what-waits-for-the-approval-of-others-is-said) who is in the list. An AI or a program can ask.
- **Who may ask, and who may say yes, is said by two other rules**, of `approval_request` and of `approval`. At first they let the owners alone. Under the line you choose who else, and the page makes the lines ready in the drafts of those rules, for this one action.
  - Who asks sees what they asked for and what was said to it, a no and its reason too, and takes it back.
  - Who says yes sees what is asked for, and takes back what they said.
  - Nothing is changed there by itself. You read the lines, save them and put them in force on the page of each rule.
  - Each of the pages says what is changed in this tab and not saved yet, and leads to it. What you had changed there before stays, and the page says that it is there too.
  - Whoever you name anew takes the place of whoever you named before, unless you changed that line.
- The page of a version says it again while owners alone may ask or say yes.

An action that the rule names in another place, as under a `not` or in a group, stands under "Advanced" and has no button.

**The box of a condition** opens with "Advanced…", at the first condition of "When", or at a new one where there is none, and with "Change" at a condition that no card says. It has all the conditions of the line.

- Under that list stands **"Count or add up…"**, for a number that the rule has to work out first ([below](#a-number-that-a-rule-counts)).
- On the left stands what a condition may read, with a search: the record, as it is, before the change and after it; who asks, and how; and what the rule counts. What the actions of the line cannot read says so and takes no press.
- In the middle stand the conditions. Each is a name, a comparison, and a value, several values or another name. A group says "All of these", "Any of these" or "None of these".
  A rule nests [two levels deep](policy-reference.md#what-is-refused-when-the-document-is-read), and one where the line lists fields, so what would go deeper is not offered. Beside an action or another condition "None of these" is too deep: say the opposite of each there.
- What the page has no boxes for is shown as it is written. It stays as it is until you take it away.
- On the right you choose who asks for what on which record, as in a trial (below). **"Is it so?"** then says of each condition and each group "So here", "Not so here" or "It cannot be told here". The service says it.
  A change is judged on the record as it is and as it will be, so it may be "So before the change, not after it". A line that allows has to be so on both, and one that refuses does so where one of them fits.
- So "Status is New" never holds for the step that makes it Approved. The page says so before you try it, and changes it to the status before the change. Where the line has actions with no record before, as to open or to create, give the step a line of its own.
- Where a value may be empty, the box says what a comparison with it comes to.
- "Undo" takes back what was changed in the box, one by one. "Put it in the line" leads back. Nothing is saved by it, and the box asks before what you changed in it goes.

#### A number that a rule counts

"Nobody but an owner approves an invoice whose maker has more than 3 warnings": the rule counts the warnings first, and a line compares the number. "Count or add up…" makes one, in a box of three columns.

- **On the left the lists of the app.** In the middle how many there are of one, or the sum of a number that it has. What stands over it says what is worked out: "Count", "List: warnings", "Account: This invoice · Maker".
- **Whose they are has to be said**, and nothing is chosen for you. What is offered is what the list has, a field and who or what it is: "Account: The one who asks", "Account: This invoice · Maker", "Maker: The one who asks";
  an edge that the invoice has too, "Customer: This invoice · Customer"; the edge that points at the invoice, "Invoice: This invoice"; and "All warnings, whoever they are about".
  A list may be counted for each invoice only where [an index serves](policy-reference.md#what-a-save-refuses-and-what-it-warns), which is for whoever writes the schema. So a choice that the service would refuse for that is not there, and the page does not say so.
- **"Only those"** takes conditions on the fields of that list, in the same boxes. A value may be a field of the invoice too.
- **On the right the number that comes out**, for somebody and one record, as the service says it. Of a list that you may not see whole it says none. The rule may count it all the same.
- **The box says what holds and is not seen in a number:** deleted records are not counted, and where nobody is known to have made the invoice there is no number, so a line that refuses will refuse it.
  One of them whose number is empty makes a sum that nobody can tell: "Only those that have one" leaves it out. And one that names nobody is nobody's.
- **A rule is asked before the write is stored.** So an invoice that is being made is not in a number of invoices yet, and one that is being changed is counted as it was: "nobody makes more than 500 of invoices" takes one of 900 from whoever has none, and then no more.
  The box says which of the two holds for what the line is about. What only a create reads is not offered "of this invoice", for a new one has nothing of its own yet.
- Whoever has no account in the app, as a program or somebody who signs in elsewhere, has none of what names an account: the number is 0 for them.
- "Use this number" leads back to the conditions, where it stands as a name and waits for what it is compared with. The page calls it after what is counted, and you may give it another name. Equal numbers are one: where the rule has it already, the box says under which name.

**"What it counts"** stands under the lines: each number with how it is worked out, and the lines that read it. One that is read is not taken away.
"Change" says first which lines change with it. What the box cannot say, such as an average or a path, is read there, and its numbers are changed by a press.
The yeses that a line waits for are none of these: they belong to their line.

#### A value, the check and the trial

**A value is changed in its card.** One under "Advanced", in what the rule counts or in a table of values is pressed there: a number, a text, one of a closed list, a person, a record, a day, a time or a length of time. Enter takes what you give, and Esc leaves it.

- **A person or a record is chosen from its list**, and no id is typed. A value in something that several lines count with says so first: "This changes 3 lines", with their names.
- **The key of a line stays as it was**, whatever its name is by now. It stands under "Exactly as it is written".
- **Nothing else of the rule is changed,** but that a number may lose the zeros at its end: 1.50 is 1.5, and says the same.
- **What the page does not know is shown as it is written** and stays so. Press **Edit formula** beside a comparison value to work it out.
  That of a table of values is changed on the page of the table, and "New version" there is the form in which its lines are written: they have no box of conditions.
- **Check** asks the service what a save would answer, and keeps nothing. A fault leads to its value, its condition or its line. A line that opens nothing says so where it stands, with the lines that are why. "It can be saved" says no more than that: read what it changes on the page of the version.
- **"Try it as…"** asks what the change does before it is saved, as below.
- **Save as a new version** leads to that page. The new version is not in force.
- **What you changed stays in the tab**, for each rule, through a reload, a lost session and a visit to another page, until you save it, throw it away or sign out. Where the browser cannot keep it, the page says that it is lost before you leave.
- **Somebody else may put another version in force meanwhile.** The page then says who changed the rule and when, shows what is different, and lets you go on with yours or start again from theirs. It never puts the two together.

**A rule is tried as somebody else.** "Try it as…" stands on the page of a rule, on that of a version and where a rule is changed, and "Try as…" on a record, for whoever may [`evaluate`](policy-reference.md#trying-a-table-evaluate). Nothing is written.

- On the left you say who asks, whether in person, through an AI or a program, what they do, and with which record: one that is there, or one that you make up. The page asks for what the rule reads, and for nothing else.
- **What the app does not know it asks**: "Suppose that Bob is an owner of the app?" begins without an answer, and begins again with another person.
- On the right stand the rule in force and your change side by side: allowed, refused, waiting for the approval of others, or not to be told, because the real request would be refused unless the app itself fills in what is missing.
  Each names the line that decides, and what of the nearest line is not so.
- **"Not possible now"** is a step that does not begin from the state of the record, whatever the rules say. What they would say stands under it.
- Under a stored record stand the fields that were looked at, as far as you may see them.
- Where a condition reads a field that you may not see, the page says which, and offers to make a record up. Where a line counts records, that one is not among them. Of a list that you may not see whole nobody can tell you anything, and the page says that.
- What no rule reads is not asked for: a secret and a file. The page says that the request needs them too.
- When somebody puts another version in force meanwhile, the page reads the rule again and says so.
- "Allowed" says that the rules allow it. A check of the app, a value that is taken or what a sign-in may be used for can still refuse it.
- "Back" leads to the line that was open, with your change as it was. What you typed to try it stays in the tab too.

- **A new version changes nothing until it is put in force.** Until then it says "Not in force", and its rule, the list of the rules and the menu say that a newer version is not in force.
- That is said of every version that is newer than the one in force. One that was in force and was left is said so too, but to whoever may read [the audit trail](audit.md), which tells the page which those are.
- **Read what it would change, then press "Put in force…"** on its page. An AI needs [the yes of a person](policy.md#approvals) for that.
- **"Who this change could affect"** has a row for each before you press: who, how they come ("In person", "Not an owner"), what, and the answer now and after.
  "Never" and "Always" hold for every record. "Maybe" hangs on the record or on the sign-in. Where a step opens for some fields alone, they are named. "Nobody else who signs in is touched" is said only where it is so for everybody that no line names.
  Below it stand the flows and the modules whose step has another answer, with when it is. Where one of these could not be checked, the page says so.
- **A line that opens nothing is said in the open**, with the lines that refuse what it would allow, or already allow it.
- **"Written by" names the agent** where it had a token of its own. Nothing is said of a program that used the sign-in of a person: z0 cannot tell it from the page ([auth.md](auth.md#who-is-calling-the-kind)).

**A new version is judged by its difference.** Its page shows each row that is new, taken away or changed, as it is now and as it would be, and counts those that stay. A row whose title alone is another is shown with both titles.
In a table of values, where the first line that fits decides, a new line says where it stands. "Put in force…" shows the same before the yes, and so does "Go back to this…" on an older one.
The button takes no press until everything that the page says over it has come.
Where the window is too low for all of it, "There is more to read" stands beside the buttons until the end is in sight.

### Asking for an approval, and giving one

**What needs a second person is asked for on the record.** Where a rule refuses an action until others approve it, the record says so and has "Ask for approval…".
The request is for this action, on the record as it is now, and is good for a week.

You may say why you ask, in up to 500 characters. Asking to put a rule or a flow in force shows what would change first, and takes no press until it has come.

The others find it under "Approvals": what waits for them, what they asked, and what is over. "Approve" and "Reject…" stand under it, on a phone at the foot of the window.
The votes run nothing: once they are enough, the record offers the action to the person who asked, for one time.

**Why it is asked stands apart from what it does.** Under the request stand the words of whoever asked, with who they are and whether an agent asked for them.
Who may not see the reason is told that there may be one. For a version stands the reason that its writer gave, under a head of its own. The change that they speak of is drawn beside them, from the two versions.
Whoever says yes may say why too, as whoever says no does.

**A request says** what will be done, to what, with which values (a hidden one is "a new value, not shown"), for a rule what changes, who asked, through which agent, and until when.
Whoever is in a list that this person may open is called by their name there. An id that is no UUID is in none:

| The id | What the page says |
|---|---|
| a short one, or an address of mail | it, between quotation marks: “alice-agent” |
| the URL of a program | its host alone, for its path may say anything |
| a long one, which tells nobody anything | "somebody you may not see", or "an agent" |

**Nobody approves here what they were not shown.** There is no "Approve" where it would count for nothing, and the page says why:

- the record has changed since, or the request was used or taken back, or its time is over;
- the person asked for it themselves or wrote the version it names, or they have voted;
- they may not read what it is about.

Nor is there one, and a "Reject…" stands alone:

- where this person is not told a part of it: of the request itself, of either version or which one is in force, or what a field holds that the request sends or a replace leaves out ("nothing, or a value you may not see → 20");
- where the page cannot compare the two at all (an operation it cannot look up).

What is not in a document is never taken for nothing: only a `patch` control that leaves the field in `writable`, or has no `writable`, says that nothing is there ([policy-reference.md](policy-reference.md#the-fields-a-read-shows)).

**A name that cannot be found holds nothing up.** An account that was deleted is in no list. The page then says so, and the exact list stands open with the id whole, so a line for somebody who is gone can be taken out.

**The exact list.** The cells help to read a change; under each line that changes stands the exact list of it.
"Exactly: 1 value changes" opens `when.all[1].gt: 10 → 15`, in the words of the document, each value as its JSON, an id whole and a character that nobody sees as an escape.

- Put on what is there now, the list gives what would be, so nothing changes that is not in it. A line that is new or gone has its text as it is written.
- A value that nobody may read back is "a new value, not shown", and one that is taken away says so.
- It is open from the start where the cells may not tell: more than one value of a line changes, both sides read alike, the page does not know a part, or two ids are drawn with one name.

**A yes that may not count.** Whoever made the record is told at the button that theirs may not, because only the rule knows.
So is the person whose agent asked: a person's yes is what an AI waits for, and theirs is one, unless the rule wants somebody else's.

**Tables decide all of it.** An application whose people ask each other for approvals needs rows on `approval_request` and `approval`, which core's first tables open to the owners alone.

A record is called by its `Title()` field, or by its first text; a number and a word of a closed list are its name only when they are marked `Title()`, and one with none is "Quote 1a2b3c4d". So give what people approve a title.

The page says that an action waits only where the service does ([policy-reference.md](policy-reference.md#approvals), "What waits for the approval of others"). An edit that waits is not said, because no form can ask for it yet.

## Flows and their runs

Use New flow to name a flow, and **New version** on its page to [build it](#building-a-flow).
Use Check again after a rule changes. Review and activate one version at a time. If activation fails, reopen both parents and check which versions are active. Review an older version to roll back.

The report links each requirement to the steps and fields that need it. When two steps write the same field, follow either link.
**Why didn’t a run start?** On a saved version, choose the record. On a record, the question appears only for flows that start from that resource. Choose a flow and a numbered version. The current version says **In force**.
The 100 newest [visible decisions](flow.md#a-run) from the past seven days say when another run was active, the flow could not read the record or the conditions of a date trigger were not met.

**A flow is read step by step.** "Flows", in the group "System", says of each what starts it. Its page has the steps in their order, each with what it does, when, with which values, what it keeps and what undoes it. A member that has no words stands as it is written.

- **A new version is judged by its difference**, step by step, with the exact list under each: a step is known by its `stepId`, one that goes into the list of another or out of it is a change, and so is the order. It is put in force, asked for and approved as a rule is.
- Give a flow a `title`: without one it is called by its name in words. Two steps whose ids read alike have the id beside the name.

### Building a flow

**New version** on the page of a flow opens the version in force with its steps one under the other, and the form of the chosen one beside them, or under it where the window is narrow.
**Go on from this one** on the page of an older version does the same with that one.

| You want | Do this |
|---|---|
| say what starts it | the first card: something that happens to a record, and only which ones; the clock, on some days at an hour in a time zone; or somebody by hand |
| add a step | on an empty flow one of the buttons, then a plus, between two steps or in a way of an "if": **Work out a value**, **Call an action**, **Wait for a state**, **Wait a while**, or **If, else** |
| use a result more than once | **Work out a value**, name the cell and press **Edit formula**. **Add a cell** for each other result. Every cell reads what was there before the step. To use a result, add another step |
| rename a cell | change **Cell name** and press Enter. Its readers follow. Change those readers before removing the cell |
| say what an action is given | type a value, press **Edit formula**, or **Take it from…** a field of the record that started the flow, or what an earlier step gave. Only what is there by then, and fits the field, is in the list. A field of any JSON takes what you write |
| take another way sometimes | **If, else**, then **Add an "else if"** or **Add an "else"**. A way is moved or taken away with its steps |
| call a step something else | **What the step is called**. Every place that reads the step follows |
| take something back | **Undo**, one change at a time |

**Edit formula** works the same way in a cell, a value sent to an action and a comparison in a rule. Choose a field by where it comes from,
or type a formula such as `round(105 / 2, 0)`. Select part of the formula and press a function to wrap it. Put text in double quotes.
The result beside it uses only the samples you enter here. Leave a sample blank for an unknown value. Type `null` for an empty value,
`0` for zero or `""` for empty text. An unavailable source is marked separately. **Apply to draft** changes the value. Samples stay on the page.

- A field of the record that started the flow is what it was then. A step that looks at the record reads it as it is by now.
- A step whose refusal is expected gives something only where it went through. Ask that of the step that reads it, and its fields are in the list.
- Where nobody can tell whether the condition of a way is so, the run stops at that step. It does not take the else.
- An "if" does not stand in an "if", and conditions nest four levels deep. The page says so where it would be more, and changes nothing.
- A step that the page has no form for, such as one that is done for each record of a list, is drawn and kept as it is. **Exactly as it is written** has the text of a step, of the start and of the whole flow, and takes a changed one.
- What is wrong or still to be said stands at its step and field, and counts at the top from the first change on. The flow is saved once nothing is left. What the service refuses leads to its place too.
- **May the flow do it?** says where the rule in force refuses an action to the flow on every record, and of a wait whether it may see the record. It grants nothing. The report of the saved version says the rest.
- Save the version to try it. It can stay a draft.
- What you changed is kept in this tab until you save it or drop it.

### Trying a flow

Choose **Try this flow** on the saved version. Pick an existing record or enter its ID.
For **My own sample**, enter a JSON object with the fields the steps read. For an edit you can supply the previous record too.
A manual flow or a schedule needs no record.

Choose **Preview**. The diagram marks the path. Follow a step to its values and their sources beside the diagram.
A **Compute** step shows the formula for each cell. The preview and the run show the result by the same name.
If a formula fails, look for the name of the cell that failed. On a phone the details come first. The preview stops at a hidden or missing value, a wait or the first call.
The page shows what would be sent and leaves the call unsent. It uses your view of the record.
[Trying a saved version](flow.md#trying-a-saved-version) explains when a start is assumed.

### Runs of a flow

A refusal or an expired wait that the flow expected appears as a completed step. Its history says what happened.

**A stopped run says why first.** "Flow runs" begins with those that stopped: the flow, the record, why, and since.
The page of a run says it in a sentence, with the name of the record: which line of which rule refused what, with the way to that line, or what did not come in time. Then there is one thing to do next:

| Why it stopped | What the page offers |
|---|---|
| a refusal, a wait that was over, something that is missing | "Try again". The run goes on from that step, and does nothing twice |
| nobody knows whether a step was done (its answer was lost) | the way to the record it was about, then "It was done" or "It was not done", a minute after the last send at the earliest. "Try again" is not there until somebody has said it |
| a step may have been done, or the run may be on its way back, and the person may not read which | nothing: the page says that somebody who can see it has to look. Nothing is tried again or undone from there |
| it was being undone, and that was refused | "Undo what was done", which goes on where it stopped |

**"It was done"** names the call and the record before the yes, and asks for nothing else: z0 reads the outputs of the step itself ([flow.md](flow.md#settle)).
It is not offered to somebody who may not see that record, or may not open the list of what the step makes, nor where a later step needs what the step made and z0 cannot find it.

**"Undo what was done" and "End the run"** are in the menu. Each asks first and names the steps that are undone, the last first, and those that stay done; where the page cannot name them it does not offer it.

- The engine goes in order, so a step that has no row in front of one that has is one this person may not see, and then neither is offered.
- The page reads the newest 2,000 rows of a run: of one that has more it says so, and offers neither.
- What has changed meanwhile, in another tab or by somebody else, is shown again before anything is pressed.

**Under it is what has happened**: each step with its record, its tries, who said what became of it, and the steps that are ahead. Where the person may not see the flow, the record or the steps, the page says so.
An owner may do all of this from the first day; for anybody else it is a row of `flow_runs` ([flow.md](flow.md#who-may-act-on-a-run)).

## OAuth scope descriptions

When creating or editing a client, open **Choose scopes** or choose **An assistant**. Search the code, operation label or explanation. The list follows the local issuer's supported scopes. Searching changes no selection.
Check the review before saving. A code the issuer no longer offers can still be present on a saved client.

The built-in provider supplies one optional read through `server.scopeDescriptions`, a path relative to the page's API base. The response belongs to the signed-in viewer and is never cached. A viewer who cannot list a resource sees only its scope codes.
If the provider supplies no descriptions or the request fails, the codes still work. The UI makes no request to an external issuer.

## Personal API keys

With the built-in provider, [create a key or activate a pending key](identity.md#making-a-key) from **API keys**.
Copy the secret before leaving the confirmation dialog. Use the key's record to revoke it.

## The settings

**MCP server** appears in Settings when the app reports a public resource. The address includes the configured path.
A mounted HTTP route describes this deployment. A proxy, a firewall or the client can still prevent access.
A GET returning 405 is expected for a stateless MCP server. The page makes no probe and does not contact external issuers.

Follow **Accept HTTP requests** to pause or resume a mounted server. **Collect recent activity** controls collection separately.
**Check this instance** reads the running server and the [recent activity report](mcp.md#recent-activity) for authorised operators.
A saved setting can differ from a deployment pin. The report shows the effective values on the instance that answered.

For a local issuer, follow the links to the existing CIMD, DCR and token settings. They apply across the provider.
Changing one uses the ordinary confirmation and approval process. A refused or pending request does not change the displayed limits.
For a public client the access, idle and absolute limits each use the shorter duration of the pair.
The panel confirms a limit only from visible overrides. A declared default appears beside **Unknown** when an override could be hidden.
Pinned, redacted or incomplete information can leave a limit unknown. Registration and consent still depend on server decisions.

"Settings" is there when the application has `contrib/settings` ([settings.md](settings.md)). It has every setting that the release declares, not the changed ones alone: what it is, what is in force, the default where that is another, and the bounds.

- "Change…" and "Back to the default…" stand where the rules allow them. A duration is said and typed in days, hours and minutes.
- A setting that the deployment has pinned is only read. One that is not `Live` says that a change counts at the next start.
- The value of a `Redacted` one is not shown, and neither are its default and its bounds.
- **A setting is called by the last part of its key, with its `Doc` under it, so write the `Doc` for the person who changes it.** A request for approval says beside it which part of the app it is of, and the whole key where two would still read the same.

Going back to the default can be asked of a second person as any other action. That a change needs one is only said: no form can ask for it yet.

## The forms

"New" stands on a list, and "Edit" on a record and in the menu of its row, where the document has the control. Both are pages with an address (`/app/orders/new`, `/app/orders/<id>/edit`). What a form asks is read from the `_fields` of the document and from nothing else ([hypermedia.md](hypermedia.md#5-fields)):

| In the schema | In the form |
|---|---|
| `String`, `Email`, `Phone`, `URL`, `Domain`, `IP`, `CIDR` | a line; on a phone, with the keys for it. A phone number may be typed with spaces |
| `Text`, `JSON` | several lines. A JSON text is read as it is typed, and its numbers stay exact however long they are |
| `Int`, `Decimal` | a number, with or without its thousands marked as the page shows them to this person: "1,250.50" for one, "1.250,50" for another, in the digits of their language too. What two countries read in two ways, "1,250", is not guessed: the page asks which they mean. A decimal is a text from the key to the database, never a float |
| `Bool`, `Enum` | all the words in sight when there are three at most, else a select. "Not given" is one of them for an `Optional()` field |
| `Date`, `Time` | the date input of the browser; a time is by the person's own clock, whose zone is said |
| an edge (`z0.To`) | the record, found by a part of its name as in the filter of a list. A record the person may not read is "Unavailable", and nothing of its id is shown; one they may read that has no name is "Record 1a2b3c4d", the first characters of its id, as on its own page |
| `File` | what it takes and how large is said, and looked at, before it is sent; it is sent as soon as it is chosen |
| `Secret()` | the input of its type, which hides what is typed until the person asks to see it: on the screen, not from a screen reader, which may say it aloud. The browser is told to keep nothing of it and to check no spelling. What is stored is never shown: left empty, it stays. What is typed in a secret `JSON` is merged into what is there, and the form says so |
| `Label`, `Comment` | the label, and the sentence under the field. A field with no `Label` has the words of its name, a short form as people write it: `api_key_id` is "API key". Write one where a person would ask |

A form is called by the name of the resource: "New purchase order" for the type `PurchaseOrder`.

- **The order.** The field that names the record comes first, then the records it names, then the others in the order you declared them, or all of them in [the groups you name](#what-you-say-in-go). A group does not fold, so a fault in it is never out of sight.
- A field that may be left out is called "optional"; one with a `Default` begins with it and is not called required, nor is one that a Hook fills in.

**What is not written here is shown with the reason**, or is not there. A new record is not asked for what an action sets (`Strict()`) or the application fills in (`HookSet()`, `Generated()`).
An edit shows both as text, with the actions that do change it, or whose step that is, and an `Immutable()` field too.
A field that the `writable` of the document leaves out is shown when it has a value, and is absent otherwise, because it may have one that this person cannot see.

**A fault is said at its field, in words**, when the field is left or the form is sent, and never while it is typed: typing takes the fault away, and it is judged again when the field is left.

- A screen reader hears it once, with the name of the field. The focus goes to the first, in the order they stand on the page.
- What the service refuses lands there too, by the `field` of each of its `errors`. An error that is of no field on the page stands over the form, with the text of your Hook as you wrote it.

**What was typed is not lost:**

| What happened | What the person finds |
|---|---|
| somebody else changed the record first (412) | what they changed is in the form now, and what was typed stays. A field that both have changed shows the two side by side, to choose from. Nothing is sent before the person sends it |
| a field may not be written any more, or the form is not offered | what was typed in it, with a button to copy it, for as long as the page is open |
| the session has ended | the way to the login, and after it the same form with what was typed; the dialog of an action opens again |
| the answer was lost, or there is no connection | that nobody knows whether it was done, and the same button, which sends the same request with the same `Idempotency-Key`: it is done once at most, after a load of the page, a new sign-in or a refusal by something in front of the service too. When the text was changed since, or a day has passed, it is another request, and the page that comes back says to look first |
| Back, a link, "Cancel" or Escape by mistake, the tab closed | a question, only when something was typed |

**Where a draft is kept.** While the page is away, in the storage of that one tab of the browser (`sessionStorage`): the texts of the form, never a secret and never a file, which have to be given again.
It is read by the person who typed it and by nobody else: it goes when they sign out, and when another person opens the page.

**On a shared computer, sign out.** The draft ends with the tab, but a browser that opens a closed tab again ("Reopen closed tab") gives the storage of the tab back, and the draft with it.

**One send makes one record.** A form has one `Idempotency-Key` until it is done or its content changes, and a double press and keys that are held send once.
Enter in a field sends nothing, because a code that is scanned ends with one: Ctrl or Cmd and Enter sends the form from anywhere in it.

- A new record then opens; "Create and add another" (with Shift, by the keys) begins the next at once, for who enters many.
- An edit goes back to where it was opened, and sends what was changed and nothing else, with the version that was read.

**Prefer a rule that allows `patch`.** Where the service has `update` and no `patch`, an edit sends the whole record, and says so: a field with a value that this person may not see would lose it ([policy-reference.md](policy-reference.md#the-fields-a-read-shows)).

A value that a service shows once, such as the key of a [Digest](schema.md#digest) field, stands in a dialog until the person says that they have kept it.

## A page of your own

When one screen has to be yours, a board, a counter for the front desk, you write that one in React and keep the rest. [`examples/ui-page`](../examples/ui-page/README.md) is
a whole app with one: a board of repairs, whose cards are moved by the actions of the record. Who writes no page needs none of this, and no Node.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="screens/board-dark.webp">
  <img src="screens/board-light.webp" width="830" alt="A board of bicycle repairs inside the menu of z0 UI, in three columns: Waiting, In progress and Ready to collect. Each card has a button for the next step, Start, Finish or Hand over, and a menu for the rest.">
</picture>

**In Go**, say that there is a page, and who has it:

```go
//go:embed web/dist
var dist embed.FS

files, _ := fs.Sub(dist, "web/dist")
u, err := ui.New(schema.All, ui.WithSession(sess),
	ui.Bundle(files),
	ui.Page("/board", "Board", ui.Need("repair", z0.OpList)))
```

The page is at `/app/board`, before the lists in the menu of whoever the rules allow what it needs, and the first page they come to. For anybody else it is not there: its address answers 403 with
a screen that says so, and neither its path nor its title is in the page they are sent. A page is opened with no record in hand, so a `Need` is an operation that is judged without one: `z0.OpList`, or `z0.OpCreate` for a
page with a form (asked for a record that holds nothing yet but who makes it, so a rule that reads what else is in it cannot say yes). With several, a person needs them all.

**The page is a convenience, and the rules decide.** What it reads and does goes through the API as the person of the session, which judges each call as it does any other. The
files of your build are public, like z0's own, and the script holds the paths and the words of all your pages: write no secret into them. The 403 tells whoever guesses an address that there is a page.

**In a folder `web`**, three files. `vite.config.ts`:

```ts
import { z0ui } from '@agentum-cloud/z0-ui/vite'
import { defineConfig } from 'vite'

export default defineConfig({ plugins: [z0ui()] })
```

`src/main.tsx` starts the interface, z0's own screens among it, with the component of each page:

```tsx
import { start } from '@agentum-cloud/z0-ui'
import { Board } from './board.tsx'

start({ pages: { '/board': Board } })
```

and `src/board.tsx` is the page. `vite build` writes `web/dist`. There is no `index.html` to write: the page, its policy and its nonce are z0's, and your build gives the files
it loads. After a change, build and start the app again. Take the npm package of the release your Go program is built with.

| Name | What it is |
|---|---|
| `start({ pages })` | starts the interface, once, with the component of each page by its path |
| `Heading` | the title of the page, and what stands beside it |
| `RecordList`, with `list="/repairs"` | [the list](#the-list). What it shows is in the address of your page, so a page has one |
| `RecordDetails`, with `record="/repairs/<id>"` | [one record](#a-record-and-its-actions), whole |
| `RecordForm`, with `list` for a new record or `record` for an edit; `onDone`, `onAway` | [the form](#the-forms): the draft, the one record for one send and the change of somebody else work as in z0's own. A page has one form at a time |
| `RecordActions`, with an `item`; `card` where it has little room | what this person may do to the record now, with every question and answer |
| `RecordValue`, with an `item` and a `field` | the value, as z0 draws it, another record by its name; nothing when the person may not see it |
| `useList(href)`, `useRecord(path)` | the records, to draw in your own way. The state is `loading`, `ready` (with `data`) or `failed` (with `problem`), and `again` reads again. An `item` has its `name`, the `path` of its page and the record (`doc`). What an action has changed is in them at once |
| `useClient()` | the client of the API ([`@agentum-cloud/z0-sdk`](../contrib/ui/web/packages/sdk/README.md)), for anything else. What you write through it is not in `useList` before `again()`, nor is a record that `RecordForm` has made. A write needs `newDraft` of that package: install it too, at the same version |
| `Notice`, `ProblemScreen`, `Skeleton` | nothing to show, what the API refused and what to do about it, a place that is loading |
| `Button`, `Link` | a button; a link to a page of the app, which asks first when a form would lose something |

Nothing else can be imported, so nothing else changes under you without a line in the [changelog](../CHANGELOG.md).

**It looks like the rest** when it uses the names of the theme: Tailwind's classes are read from the files under `src`, and a colour, a radius or a shadow is one of
the theme (`bg-card`, `text-muted-foreground`, `rounded-lg`), light and dark. A class that names another colour (`bg-red-500`) is none.

**What cannot work stops the start**, or says so on a page that can be read:

| What is wrong | What happens |
|---|---|
| a page with no `Need`; a `Need` of a resource or an operation there is none of, or of one that is judged on a record; a path that is a list's (`/repairs`) or under it, or is given twice; a page and no `Bundle` | `ui.New` returns an error that says which |
| a page at or under the list of a plugin, which `ui.New` cannot know (`/users`) | the list stays, the page is there for nobody, and an error in the log names both |
| a build with no manifest or no entry, with a file that is named and not there, with an `index.html` of its own, a file that a browser opens as a page, a source map (it holds the paths of the machine that built it) or no licences of the code it ships | the same. The preset writes a build that has none of these faults, with the licences of every package in it, and stops when it is asked for a build for development |
| a page that `start` was given no component for | a screen that names its path, for whoever has the page |
| the build of a release whose page config is another version | a screen that names the two versions |
| a component that throws | a line in its place that the page has failed; the menu stays |

The policy of the page is the same as with z0's own build ([below](#the-pages)): a script runs only with the nonce, or loaded by one that has it, and a font, an image or a call goes to
the app itself. A package that writes a `<style>` element or loads something from elsewhere is refused by the browser, which says so in its console.

## The theme

The module gives an application the theme of its interface as two resources like any other: the API, OpenAPI, hypermedia, MCP, events and the permission table are the ones every resource has, so an agent uses the same endpoints as a person.
The module writes no SQL and has no writer of its own: it declares two `z0.Schema` types and a Hook.

```go
th, err := ui.NewTheme(myTokens, fonts...) // myTokens: the application's own tokens, in code (may be empty); fonts: the families it hosts
if err != nil { /* a bad token or family name stops the build of the app */ }
u, err := ui.New(append(schema.All, th), ui.WithThemes(), ui.WithSession(sess))
if err != nil { /* handle the error */ }
app, err := z0.New(schema.All, u.Plugin() /* , WithAuth, a store ... */)
```

`NewTheme` checks the base by the grammar and the contrast floor, and the family names by `theme.CheckFont`.
A `ui.UITheme` made some other way is not checked at that point: its Hook refuses every write while its base is unfit (422 `hook_refused`, the text names the base theme).

## The resources

| Resource | What it is |
|---|---|
| `ui_theme` (`/ui_themes`) | a name and `tokens`: an object `{light, dark, shared}`, each a map from a token name to its value. It holds only what it changes. Immutable: a change is a new theme. `warnings` is kept by the module. |
| `ui_appearance` (`/ui_appearances`) | the pointer to the theme in force, an edge `theme` (`theme_id`). One live record for the application (the unique field `slot`: a second one is 409). `PATCH` moves it, and an older theme is the rollback; `DELETE` resets to the application's own theme and z0's default. The theme it names cannot be deleted (409 `referenced`). |

### The tokens

A token is one of a closed set, in the groups `light`, `dark` and `shared`: at most 50 tokens in each, at most 16 KiB.

| Group | Its tokens |
|---|---|
| `light`, `dark` | the colours of a mode: the Design System's semantic pairs, the chart, the sidebar and the shadow colour |
| `shared` | the radius, the letter spacing, four shadow lengths and the shadow opacity, three font stacks |

**The value is checked by a closed grammar** and answered in its normal form. It is never copied into a stylesheet: the grammar parses it and the output is built again from what was parsed.
Anything else, and every form that would end a declaration or open a rule (`};`, `@import`, `url(`, a comment), is a 422 `hook_refused` naming the member.

- **A colour** is hex, `oklch()`, `hsl()` or `rgb()`. A bare `0 0 0` triple and a hex without `#` are normalised; `transparent` is read as `#00000000`.
- **A length and a number** have their own forms.
- **A font stack** names the families the application hosts (`UITheme.Fonts`), Inter, JetBrains Mono, and the local system families the grammar lists:
  Segoe UI, Roboto, Noto Sans, Helvetica Neue, Arial, SFMono-Regular, Menlo, Consolas, Liberation Mono, BlinkMacSystemFont, and the generic names.

**A surface takes no alpha below 1**, whichever way it is written, because the floor cannot read what shows through it.
A surface is the `On` of a pair of the contrast rule: `background`, `card`, `popover`, `primary`, `secondary`, `muted`, `accent`, `destructive`, `success`, `warning`, `info` and the sidebar's. `border`, `input`, `ring`, the charts and the shadow colour keep theirs.

**An `oklch()` colour outside the sRGB gamut** is refused when a linear channel lies more than 0.02 outside, because a screen draws it clipped, with less chroma, or (wide gamut) as it is.

- Inside the tolerance the floor takes the worse of the clipped and the unclipped reading, so a pair at the floor holds on every screen that clips or shows the colour as it is.
- A browser that lowers the chroma instead lands within about 0.015 of relative luminance of the clip, so a pair at exactly 3:1 can read about 2.8:1 there.
- The tolerance is kept because 5 of 40 community themes lie slightly outside the gamut (none by more than 0.02), shadcn's own red among them.

## The contrast floor

The Hook merges the stored tokens over the application's `Base`, then over z0's default, and reads the contrast of the result, mode by mode, never of the stored part alone.

- **Refused** (422, code `below_floor`, the detail names the pair and both ratios): text under 3:1 on its surface, and the primary, the destructive colour and the focus ring under 2:1 on the background.
- **Accepted and written to `warnings`** (mode, token, on, ratio, need): a pair under WCAG AA, 4.5:1 for text, 3:1 for the others.

## Who may write

`ui.WithThemes()` brings both resources with their first tables through `u.Plugin()`. Its scope is `ui:theme`. A signed-in caller reads.

- **A person or an agent that holds `ui:theme`** creates a theme and writes the pointer, under the same guards: there is no "a person applies" step. The same two delete a theme, except the one the pointer names (409 `referenced`).
- **A create is denied (403) when 50 live themes exist**: a theme never changes, so an agent in a loop would fill the store. A deleted theme counts no more.
  That number is the application's row, in the first table's `no-create-at-50-live-themes` and its input `themes`. An owner changes it in the running application.
- The input reads the live themes, but each judged request of the resource reads the whole table.
  So the rows of deleted themes stay in that read until the application purges them with its own SQL; at the size an interface reaches this costs nothing.

**The record says who**: every record has `created_kind` (`person`, `agent`, `service`, `unknown`) and `created_via` (the agent behind the caller).

- Core stamps no kind on a later write, so the pointer keeps its own `set_kind` and `set_via`, filled by its Hook at each write. This is the documented way until core records them.
  `set_via` holds 255 characters: the first 255 of a longer agent name, never a refused write.
- The outbox row carries the actor. A handler that wants the kind of the caller in the row selects it with `Handler.Match` (`Request.Kind`, `Request.Via`).

## The pages

The module embeds a built web app (React, in `contrib/ui/web`) and serves it. An application that wants it adds three lines:

```go
u, err := ui.New(schema.All, ui.WithName("Northwind Orders"), ui.WithSession(sess)) // sess is a z0.Session: the cookie, its Verifier, the path of the login
if err != nil { /* a missing session, a bad prefix, an empty name, a nil or repeated schema */ }
app, err := z0.New(schema.All, append(auth, u.Plugin() /* , a store ... */)...)
```

**Who a browser is.** With `contrib/identity`, `sess` is `id.Session()`: people sign in at the module's login and come back to the page they asked ([identity.md](identity.md#the-pages-of-your-application-z0-ui); `examples/identity` is such an app).

An application with its own identity provider builds it by hand. **Its `Verify` MUST admit browser-session tokens only.** Core trusts it and `ui` adds no check, so a verifier that also admits a service's or an agent's token lets that token open the page and the API as a cookie.
The login is a public `Route` of the application.

`New` checks what it is given and reads the embedded bundle; it opens nothing and makes no request. `u.Plugin()` is the one thing to give z0.

| Option | What it says | Without it |
|---|---|---|
| `ui.WithSession(sess)` | who a browser is (required) | `New` returns an error |
| `ui.WithName(name)` | what the application is called: the top of the menu, the title of the tab | the last word of the path of the program's Go module (`github.com/acme/purchase-orders` is "Purchase orders"), `z0` for a program with no module |
| `ui.WithLogout(path)` | the path that ends the session, by a `POST` ([below](#signing-in-again-and-signing-out)) | no "Sign out" in the menu |
| `ui.WithAccount(path)` | the page where a person looks after their own account | no "Your account" in the menu |
| `ui.WithPrefix(path)` | where the pages are | `/app` |
| `ui.WithBreakpoint(px)` | the width under which the menu is a sheet that a button opens | 768 |
| `ui.Page(path, title, ui.Need(resource, op))`, `ui.Bundle(files)` | [a page of your own](#a-page-of-your-own), and your build that has it | z0's own screens |
| `ui.Menu`, `ui.Submenu`, `ui.MenuIcon`, `ui.Resource` | what stands where, and with which icon ([above](#what-you-say-in-go)) | the order of the documents |

At the foot of the menu is who is signed in: the claims `name` and `email` that the session's verifier gives (those of OpenID Connect), else the actor. If your verifier
gives neither, a person reads their own id there.

| Path | What answers |
|---|---|
| `GET /app` and every path under it but `/app/api` | the page (`index.html`): a browser with no session is sent to the login with 303, a call of a script gets 401. Another method is 405. What the page carries is under [The policy of the page](#the-policy-of-the-page) |
| `/app/api/...` | the API of the application as the person of the session, from the same origin only (the cookie; a request that carries an `Authorization` header is the API's own and is not limited to it); nothing is proxied or re-signed, and what a person may not do is refused as the API refuses it. The API writes the prefix into its hypermedia hrefs (`/app/api/orders/…`), and the bundle follows them as they are. |
| `/app/theme.css` | the stylesheet of the theme in force, light and dark: the stored theme, read through the API as the person of the session, over the application's `Base`, over z0's default. When the person may not read the theme, or what is stored is not valid any more, it is the theme of the application, so a page never loses its colours. It needs the session, as the page does, and is kept by no cache. It goes out in gzip to a browser that reads it. |
| `/app/icon.svg` | the icon of the tab: the first letters of the name of the application (`ui.WithName`) in the colours of the theme. It needs the session, as the page does, so it tells nobody else what the application is called. |
| `/app-assets/<name>` | the files of the bundle, public, by their hashed names, `Cache-Control: public, max-age=31536000, immutable`. A script and a stylesheet, of your own build (`ui.Bundle`) too, are packed once at the start and go out in gzip to who reads it, with `Vary: Accept-Encoding`. Only the files the build's manifest names are served. |
| `/app-assets/THIRD-PARTY-NOTICES.txt` | the licences of the code the bundle ships, public, `Content-Type: text/plain; charset=utf-8`, `Cache-Control: public, max-age=3600` (a stable name, so not immutable). The manifest may not name it. |

**The answers of the API and the page itself are not compressed.** They hold what is secret beside what a stranger may have chosen, and the size of the two compressed together tells the one by the other (the attack BREACH).
A proxy of yours that compresses should leave out everything under the prefix, but for the theme.

### The policy of the page

Each page carries `Cache-Control: no-store`, a fresh nonce on every script and link, and a `Content-Security-Policy` without an inline source:

```text
default-src 'self'; script-src 'nonce-…' 'strict-dynamic'; object-src 'none'; style-src 'self' 'nonce-…'; img-src 'self' data:; font-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'
```

Core adds `frame-ancestors 'none'`.

- **A script runs only with the nonce of the request**, never because it is of the same origin. The origin serves what people stored (a file field's download is a URL of the same origin), so `'self'` is not in `script-src`; `'strict-dynamic'` lets the script that has the nonce load the others.
- **A `<style>` element runs only with that nonce too.** One part of the bundle makes one, the lock that keeps the page from scrolling behind an open menu, and it is given the nonce by name.
  A `style` attribute in markup is blocked. The bundle's own styling is the stylesheet file and the CSSOM, which the policy admits.
- The policy sets no `require-trusted-types-for`. The one way a React 19 page turns a string into markup is `dangerouslySetInnerHTML`, which the web gate forbids, and the `innerHTML` uses in the bundle are React DOM's own.
- The browser tests assert that no screen has a violation of the policy (`securitypolicyviolation` events and console errors). So a dependency that needs an inline style is found by a test, not by a user.

`<html lang>` is set to the best match of the request's `Accept-Language` among the languages the application has text for: English, the text the bundle ships, by default.

### Light and dark, and the cookies

The person chooses light, dark or the device's setting. The server reads the choice and writes the class of the page and its `<meta name="color-scheme">`, so a dark page does not flash white. Another tab takes the new colours when it is looked at again.

| Cookie | What it holds |
|---|---|
| `z0_mode` | light or dark, for a year, under the prefix: a preference and never a credential; any other value counts as the device's |
| `sidebar_state` | whether the sidebar was left open |
| `z0_menu` | which groups of the menu were opened and closed: their places, with the mark of the person they are of, so that another person of the same browser begins with their own |

`z0_menu` stays for a year, after the person has signed out too. The mark is a digest of the actor.
Where that is a random id, as with `contrib/identity`, it says no more than that somebody else was here. Where it is an address, whoever has the browser can test a guess at it.

### Two people in one browser

**A page is used by the person it was given to.** A browser has one session for all its tabs: when somebody else signs in from a second tab, the first still shows the records of the one before, and what is pressed there would be done as the new one.

So the config of the page holds a mark of its person (`user.mark`, a digest of the actor), and the page sends it back in the header `Z0-Person` with every call, a read or a write.
When it is not the mark of the person of the session, the answer is 401 with the code `another_person`, and the API never sees the call.

- After such a read the page loads again as the new person; after such a write it says that nothing was done, and leads there.
- **The header guards against a mistake and not against an attack.** It is no secret, and a call without it (a page of your own under the prefix, the SDK alone) goes on as the person of the session, who may do no more than the API allows.

### The prefix and the config of the page

The prefix (`ui.WithPrefix`) is a clean path of slash-separated segments of letters, digits and `-._~!$&'()*+,;=:@` (no escape, no space, no non-ASCII), so it is the same text in the page config and in the URL the browser asks.
z0 refuses one that is equal to, under or over a resource, a name of z0 or a public path, and `New` refuses one that meets `/app-assets`.

The page carries one JSON document, `<script type="application/json" id="z0-ui">`, which the bundle reads once:

- the version of the config: `1`. A bundle refuses another, and says so on the page; it goes up when a bundle that is published could not read the config any more;
- the name of the application, the breakpoint, the prefix, the API path and the files;
- who is signed in: their name, the id of the actor, by which the page knows what is theirs, their mark, and what the sign-in says they are (`kind`: a person, an agent, a service, or unknown);
- whether the application has a resource of its own at all, and one entry for each resource that this person may list, with its path, what it is called and the columns and groups said for it ([above](#what-you-say-in-go));
- the lists of the application that have no rule in force (`closed`), for whoever may write one, and for nobody else; and those whose rule in force lets this person list nothing (`shut`), for the same people;
- the menus with the drawings of their icons, pages, slots and labels;
- the lists of the system that this person may open and that their menu does not have, by which the page reads the names of people;
- the path of the `login`, and `logout` and `account` when the application gave them.

`pages` holds the path and the title of each [page](#a-page-of-your-own) this person has, and `refused` says that the address asked for is one they have not.
For now an application declares no lines, widgets, slots or labels, so those lists are empty; the menu is built by the module (below). The shape is pinned on both sides by `contrib/ui/testdata/config.golden.json`.

### How the menu is made

**It has two parts.** First come the pages of your own, in the order you give them, and the resources given to `ui.New`, in the groups you make ([above](#what-you-say-in-go)) or in the order of their paths. So give it the application's own list, `schema.All`.

**Every other resource the application serves is in the group "System"**, the last: z0's decisions and flows, the users and clients of a module.

#### Who has the group System

Whoever may read the rules of the application: the owners, in core's first tables, and whom you let list `decision`.
**An application that lets everybody read its rules shows the group to everybody.**

To anybody else it says nothing they need, for what is theirs of it, their sessions, keys and passkeys, is on the page of their account.

- `ui.InEveryMenu("login_identity", "session")` names what stands in the menu of everybody the rules let list it. The names of z0 and of the modules are known only when the application runs, so `ui.New` cannot check them:
  a name that is none is an error in the log at the first page that somebody opens.
- It is no permission: a page that is left out opens at its address, and links lead to it. The approvals are not of the group, and stand at the top for whoever may list them.

- It begins with Rules, Flows, Flow runs, Settings and "Audit trail", and goes on by title (the approvals stand at the top of the whole menu).
- What is read on the page of another record is not in it, though its address opens: the versions of a rule and of a flow, the votes, the steps, waits and scans of a run.
- It is closed until the person opens it or the page is in it, and absent for a person who may list nothing in it.
- The theme's two resources are always there, wherever you list them. An application whose theme has a `Base` gives it to `ui.New` too, `append(slices.Clone(schema.All), th)`: the page then draws that base.
- No list of names decides what is the system's: the page handler asks the API of the application which resources it has (`GET /`, [hypermedia.md](hypermedia.md)), once.

**When an edge of yours names a module's resource** (the user an employee is), `ui.New` needs that one too: give it, and say with `ui.WithSystem(identity.User{})` that it stands with the system's.

**A module's list may stand among your own.** Give `ui.New` its schema beside yours and name it in a group, as `z0 init` does with the people of the application. The rules decide who sees it, as ever:

```go
ui.New(append(schema.All, identity.User{}, identity.Invitation{}), /* … */
	ui.Menu("Money", "invoice"), ui.Menu("People", "user", "invitation"))
```

**The menu is the viewer's own.** Each of the application's resources that has a list route of one segment (`/orders`, not `/orders/{id}/lines`) may have an entry.
On each request the page handler asks `z0.Allowed` whether the person of the session may list the resource, and keeps the entry only when the answer is "allowed".

- A refusal, a question that cannot be answered and a request with no Principal each leave the entry out.
  So a resource the person may not list has neither its link nor its title in the page, nor a word of what is said of it (`config.resources` has only those the person may list).
- **One with no rule in force is there for whoever may write a rule**, by the same question about a new `decision` and a new `decision_version`, and is marked as not open yet. Which those are is read from the rules, as that person, when a resource of yours has an answer that no row decided.
- It copies the config and asks once for each resource, remembered for that request only: nothing is kept from one request to the next.
- **The filtered menu is navigation, not confidentiality.** It spares a person links that would only lead to a refusal, and it hides nothing from them.
  The API description (`/openapi.json`, `/catalogue.json`, and `GET /` under the API path) still names every resource, with its plural and its Comment, to any signed-in person. **So a Comment is never a place for a secret.**

**The title of an entry** is the resource's `Comment`, else its plural made readable (`purchase_orders` is "Purchase orders"). The titles are data in the config (never markup), and the shell draws them as text.
Core has no resource label, only the Comment, so a long Comment (up to 500 characters) is a long title; a short `Label` is a later change of core.

### Signing in again, and signing out

**A sign-in that is not enough is explained.** When the rules allow something after a newer sign-in, or one with a second factor (401 `insufficient_user_authentication`), the page says which, says that nothing was done, and links the login of the session:
`<login>?return=<this page>`, with `acr_values` when a second factor is asked.

The person comes back to the same page and asks again; the page never sends it again by itself. A login of your own reads `return` as the one of `contrib/identity` does, and may ignore `acr_values`.

**Signing out is one press.** `ui.WithLogout(href)` gives the path of the application that a `POST` ends the session at. There is no default, and with none the menu has no "Sign out". `ui.WithAccount(href)`, the link "Your account" beside it, is held to the same.

- It is checked when the application is built: an absolute path of RFC 3986 pchar segments, with no scheme, `//`, query, fragment, escape, backslash, dot segment or trailing `/`, and not `/`. `New` returns an error otherwise.
- The shell checks the same again before it draws the two, so a `javascript:` or `//host` value never reaches an `href` or an `action`.

With the identity module the call is

```go
u, err := ui.New(schema.All, ui.WithSession(id.Session()), ui.WithLogout("/end_session"), ui.WithAccount("/account"))
```

The menu sends a plain form with no field, and holds no token. Identity ends the session at once when the browser says that the form is of the application's own page, and asks first when it does not ([identity.md](identity.md#logout-openid-connect-rp-initiated-logout-10)).

**A build of your own** ([`ui.Bundle`](#a-page-of-your-own)) has the menu in it. One made with `@agentum-cloud/z0-ui` 0.9.0 or older signs out by a link, a `GET`: take the npm package of the release your Go program is built with, build again, and deploy the two together.
With the old build `/end_session` asks first, and a path that takes a `POST` alone answers 405.

**A path of your own** takes the `POST` of a form, ends the session and answers `303` to a page, `/login` for one. Three things to know:

- A route that takes a `GET` alone signs nobody out: the press is answered 405.
- z0 refuses a `POST` of another origin to a `z0.Route` (one with neither `CrossSite` nor `CrossOrigin`), so nobody else's page signs a person out. A handler outside z0 has to do that itself, by `http.CrossOriginProtection`.
- The policy of the page has `form-action 'self'`, which a browser may hold the redirects of a form to. To sign out at another site too, answer with a page of yours that leads there.

### The built bundle

It is committed (`contrib/ui/dist`), so a Go developer needs no Node. `pnpm run build` in `contrib/ui/web` rebuilds it; `bin/check --web` builds again and compares.

- **`dist.hash`** holds the hash of the sources it was built from, and **`dist.sums`** the SHA-256 of each file of `dist/`. The module's tests fail when `web/` changed without a new build or when a file of `dist/` was edited by hand.
- **The drawings of the icons** lie in the module too (`contrib/ui/lucide`, 90 kB, with the licence of Lucide beside them, which is in the notices as well). Each is the text of one SVG path, and the page takes no other.
- **`dist/THIRD-PARTY-NOTICES.txt`** is written by the build from the lockfile: each package of its production closure with its licence text, and the two parts that are copies in the sources, shadcn/ui and the font Inter.
  A minifier drops the licence comments of the code, so the file is how the licences go with the bundle.
  `dist.sums` covers it, a test fails when it lists a package other than the lockfile's production closure, and `New` refuses a bundle without it.

## What the module does not do

The table at the top says what is not there yet. The module does not check that a theme is beautiful, only that it is safe and readable.

A read that finds the session gone loads the page again, once, so that the person signs in and comes back to where they were; a read beside it (the name of a customer in a list) never does.
