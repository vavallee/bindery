### Fixed
- **Manual Import in External mode with a drop folder no longer leaves its Queue row stuck** (#4649). The row a Manual Import runs under was created without a format, so the library scan never moved it from `importExternal` to `imported` after the external tool delivered the file. The hand off now records the format it dropped. Thanks @rohan4naik.
