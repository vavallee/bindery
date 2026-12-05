### Fixed
- **A cancelled lookup is no longer sent to RanobeDB or BnF** (#4356). A request that was already cancelled could still go out when the provider had a free request slot.
