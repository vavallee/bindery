<!-- discord-preview -->
### Fixed
- **Authors with letters like ø, ł, æ, đ, ð, þ and ß now match their plain spelling** (#4801). "Jo Nesbø" and "Jo Nesbo" were treated as two different people, so a book filed by Calibre under `Jo Nesbo/` was never recognised as the wanted book and its queue row stayed on "handed off". Those letters now compare as o, l, ae, d, d, th and ss, the way accented letters like é already did. Thanks @ianstagib for the report.
