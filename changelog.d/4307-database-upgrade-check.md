### Added
- **Database upgrade check** (#4307). CI now creates databases with older releases, from v1.13.0 up to the two newest release lines, upgrades them to the new code and checks that the schema matches a fresh install and that stored rows survive.
