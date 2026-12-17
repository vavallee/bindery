### Security
- **Outbound connections keep the hybrid post quantum key exchange** (#4483). Bindery already used X25519MLKEM768 whenever the other side supports it. A test now fails if a change turns that off, and [DEPLOYMENT.md](docs/DEPLOYMENT.md) says what the connection from the browser depends on. Thanks @ifaizk5.
