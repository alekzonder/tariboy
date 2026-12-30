# Implementation comparison

Use commit f3c25e84 for the approved Storybook source. The current stories render the production components with mock RPC replies in the existing daemon fixture. No live credentials or files are involved.

The production view retains the existing workspace shell, search, server selector, Configuration and Management. Modules uses the same setting row as daemon configuration. The header reports connection status and offers a refresh action. The field shows the saved value while editing because the settings API cannot infer the running value of an arbitrary module. The restart reminder tracks this session's saves.

At 1376 × 754 and 390 × 844 compare the captures in screenshots/after with screenshots/implementation. The original three Logging matches remain editable. A Library edit can be reviewed and saved without leaving the same search results. The All settings scenario keeps separate drafts for Local and Remote. On small screens the footer can wrap.
