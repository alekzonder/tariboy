# new-thread-form Specification

## Purpose

The New thread form lets operators choose a working directory, configure a harness and review permissions before creating a thread. The Web UI and TUI each remember the operator's previous choices independently.

## Requirements

### Requirement: Remember accepted choices immediately

Each client SHALL save the last selected harness and its model, effort and permission mode locally on each accepted change. Acceptance includes picking a value, committing custom input or explicitly clearing an optional field. Form submission SHALL NOT be required.

#### Scenario: Close without creating a thread
- **WHEN** an operator selects a harness, custom model, effort and permission mode, then closes the form and discards the proposed thread
- **THEN** reopening New thread in the same client and profile shows those choices even after a browser reload or TUI restart

#### Scenario: Creation fails
- **WHEN** the server rejects thread creation after the operator accepts a new effort
- **THEN** the next New thread form still shows that effort

#### Scenario: Revert an edit or clear a value
- **WHEN** an operator cancels an uncommitted model edit and explicitly clears the effort
- **THEN** reopening retains the previous model and uses the harness default for effort

### Requirement: Restore choices by harness

Each client SHALL keep one independent set of model, effort and permission mode per harness. A change of directory on the same target SHALL preserve the selection subject to current capability checks. A harness with no saved choices SHALL start with that client's normal defaults.

#### Scenario: Switch away and back
- **WHEN** an operator configures two harnesses differently, switches back to the first and accepts no further edits
- **THEN** the first harness immediately shows its own three choices and is selected on the next opening
- **AND** switching to the second restores its own choices

#### Scenario: Change project and submit
- **WHEN** an operator changes directory on the same server and creates a thread with compatible restored settings
- **THEN** the request uses the new directory and the displayed settings, including any supported custom values, without further edits

#### Scenario: First use
- **WHEN** no saved choices exist
- **THEN** the current first-use behavior applies, including the usual permission defaults and any required explicit choice

### Requirement: Isolate local preferences

The clients SHALL keep separate preferences. The Web UI SHALL scope them to the browser origin, registered server, address, installation and account. The TUI SHALL isolate them by CLI context, target, installation and account. Neither client SHALL apply saved values from an unverified or different identity.

#### Scenario: Use both clients on one server
- **WHEN** an operator saves different selections in the browser and terminal for the same account
- **THEN** each client restores only its own selection

#### Scenario: Switch target or account
- **WHEN** an operator changes server, CLI context, installation or signed-in account
- **THEN** the form uses only choices belonging to the new scope or its first-use defaults
- **AND** a delayed response for the old scope cannot change the active form

#### Scenario: Local storage unavailable
- **WHEN** local preferences cannot be read or written
- **THEN** the form remains usable with valid in-memory choices or ordinary first-use defaults
- **AND** a failed write is reported without exposing private data

### Requirement: Check restored settings against current capabilities

The clients SHALL check harness availability and permission support for the current target and execution mode before applying saved choices. They SHALL display the effective permission mode before creation. Model and effort suggestions SHALL continue to allow custom input where supported.

#### Scenario: Restore explicit full access
- **WHEN** the operator previously selected `full-access` for this harness and it remains supported
- **THEN** the form visibly selects `full-access` and uses it on submission
- **AND** restoring the selection alone creates no thread and sends no prompt

#### Scenario: Saved permission becomes unsupported
- **WHEN** the active harness no longer offers the remembered permission mode
- **THEN** the form requires the operator to choose a supported mode before creation
- **AND** the client never silently substitutes another permission mode

#### Scenario: Harness unavailable
- **WHEN** the remembered harness is unavailable for the selected target or mode
- **THEN** the client follows its normal harness selection flow without carrying over the unavailable harness's settings
- **AND** the form remains unavailable for submission if there is no usable harness

### Requirement: Limit preference effects to New thread

Only explicit New thread choices SHALL update these preferences. Clients SHALL restrict saved form data to the four named fields. Explicit values provided by an existing creation workflow SHALL take priority over remembered defaults.

#### Scenario: Prefilled thread
- **WHEN** the operator opens “Create with these settings” from a bound thread
- **THEN** the supplied settings, including intentionally blank fields, take precedence and opening the form leaves preferences unchanged

#### Scenario: Other operations
- **WHEN** the operator edits an existing thread, forks it, creates an agent or runs a non-interactive CLI command
- **THEN** that operation neither applies nor updates New thread preferences

#### Scenario: Keep unrelated data separate
- **WHEN** the operator enters a title, directory, prompt or harness options while choosing a model
- **THEN** the saved preferences exclude those additional fields and existing draft behavior is preserved
