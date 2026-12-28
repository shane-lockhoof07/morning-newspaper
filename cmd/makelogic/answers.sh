#!/bin/sh
# Builds answers.c against Simon Tatham's Portable Puzzle Collection and writes
# puzzles with their answers, a file for each type and level, such as
# rectangles-1.txt. Then: go run ./cmd/makelogic --in DIR
#
#   answers.sh SOURCE_DIR OUT_DIR [COUNT]
#
# SOURCE_DIR is the collection's source ("apt-get source sgt-puzzles", or
# https://www.chiark.greenend.org.uk/~sgtatham/puzzles/). Needs gcc.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
src=$1 out=$2 COUNT=${3:-170}
build=$(mktemp -d)
cd "$src"
for f in dsf misc random malloc tree234 latin matching divvy findloop sort tdq combi nullfe; do
    [ -f $f.c ] && gcc -O2 -I. -c $f.c -o "$build/$f.o" &
done
wait
ar rcs "$build/common.a" "$build"/*.o
for g in rect towers tracks lightup tents pattern map bridges galaxies untangle; do
    gcc -O2 -I. "$here/answers.c" $g.c "$build/common.a" -lm -o "$build/$g" &
done
wait
export build out COUNT
# file, program, parameters. Levels go from 1 (Monday) to 7 (Sunday); the
# puzzles that come in three sizes a day use 1, 3 and 5.
xargs -P "${JOBS:-6}" -L 1 sh -c '"$build/$1" "$2" "$COUNT" "$0" > "$out/$0.txt" || echo "failed: $0" >&2' <<LIST
rectangles-1 rect 7x7
rectangles-2 rect 8x8
rectangles-3 rect 9x9
rectangles-4 rect 10x10
rectangles-5 rect 11x11
rectangles-6 rect 12x12
rectangles-7 rect 13x13
towers-1 towers 4de
towers-2 towers 5de
towers-3 towers 6de
towers-4 towers 5dh
towers-5 towers 6dh
towers-6 towers 5dx
towers-7 towers 6dx
tracks-1 tracks 8x8de
tracks-2 tracks 10x8de
tracks-3 tracks 8x8dt
tracks-4 tracks 10x8dt
tracks-5 tracks 10x10dt
tracks-6 tracks 10x8dh
tracks-7 tracks 10x10dh
lightup-1 lightup 7x7b20s4d0
lightup-3 lightup 10x10b20s4d1
lightup-5 lightup 12x12b20s4d2
tents-1 tents 8x8de
tents-3 tents 10x10de
tents-5 tents 12x12dt
pattern-1 pattern 10x10
pattern-3 pattern 12x12
pattern-5 pattern 15x15
map-1 map 15x12n20de
map-3 map 15x12n25dn
map-5 map 18x14n30dh
bridges-1 bridges 7x7i30e10m2d0
bridges-3 bridges 10x10i30e10m2d1
bridges-5 bridges 13x13i30e10m2d2
galaxies-1 galaxies 7x7dn
galaxies-3 galaxies 9x9dn
galaxies-5 galaxies 11x11dn
untangle-1 untangle 8
untangle-3 untangle 14
untangle-5 untangle 22
LIST
rm -rf "$build"
