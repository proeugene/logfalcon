# Offline update trust

Store only public Ed25519 keys here, as 32 bytes in lowercase hexadecimal.
Keep private keys and signing seeds outside this repository.

* Release public keys use `release-*.pub` in this directory. Fresh images,
  release assets and both installers select these keys.
* Field public keys live under `field/` and use `field-*.pub`. The maintainer
  tool requires explicit `-profile field` to select that trust store.
* Each store may have its own cumulative public rotation.json. Review the public
  key fingerprints, tests, installer and image checks together during rotation.

Existing installations can still trust both signers. Read the
[trust and migration notes](../docs/OFFLINE_UPDATES.md#release-and-field-trust)
before upgrading a field card.
