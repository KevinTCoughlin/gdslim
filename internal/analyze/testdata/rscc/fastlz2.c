/* Writes fastlz2.bin, a FastLZ level 2 block, for rscc_test.go:
 *   cc -O2 -o /tmp/fastlz2 fastlz2.c $GODOT_SRC/thirdparty/misc/fastlz.c \
 *     -I $GODOT_SRC/thirdparty/misc && /tmp/fastlz2 > fastlz2.bin
 * The input is fastLZ2Input in rscc_test.go: 9000 pseudo-random bytes, the
 * same again (a match 9000 bytes back, past level 1's reach), then 2000
 * zeros (a run longer than one length byte). */
#include <stdint.h>
#include <stdio.h>

#include "fastlz.h"

int main(void) {
  static uint8_t in[20000], out[20000 * 2];
  uint32_t x = 1;
  for (int i = 0; i < 9000; i++) {
    x = x * 1103515245u + 12345u;
    in[i] = (uint8_t)(x >> 16);
  }
  for (int i = 0; i < 9000; i++) in[9000 + i] = in[i];
  int n = fastlz_compress_level(2, in, sizeof in, out);
  fwrite(out, 1, n, stdout);
  return 0;
}
