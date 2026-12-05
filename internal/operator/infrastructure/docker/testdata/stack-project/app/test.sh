#!/bin/sh
# The test of the project: it reads the database of the stack and writes a JUnit report into the clone.
set -eu
fruit="$(psql -h db -U postgres -tAc 'select name from fruits')"
test "$fruit" = apple
printf '<testsuite tests="1" failures="0"><testcase name="fruits"/></testsuite>\n' > report.xml
echo "fruit: $fruit"
