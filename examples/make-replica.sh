#!/bin/sh
# Makes replica.fdb, a read-only copy of test.fdb whose book 1 is titled
# "Replica: ...", standing in for a read replica in the tests
# (FBREST_TEST_DB_URI_READ). Run it inside the Firebird container.
set -e
B=/opt/firebird/bin
D=/var/lib/firebird/data
rm -f "$D/replica.fdb" /tmp/replica.fbk
$B/gbak -b -user SYSDBA -password masterkey "localhost:$D/test.fdb" /tmp/replica.fbk
$B/gbak -c -user SYSDBA -password masterkey /tmp/replica.fbk "localhost:$D/replica.fdb"
echo "UPDATE books SET title = 'Replica: ' || title WHERE id = 1; COMMIT;" |
  $B/isql -q -user SYSDBA -password masterkey "localhost:$D/replica.fdb"
$B/gfix -mode read_only -user SYSDBA -password masterkey "localhost:$D/replica.fdb"
