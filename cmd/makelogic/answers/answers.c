/*
 * Prints puzzles from Simon Tatham's Portable Puzzle Collection with their
 * answers, one a line: PARAMS:DESC, a tab, and the move that solves it. The
 * collection's own programs print only the first part. See answers.sh.
 */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "puzzles.h"

int main(int argc, char **argv)
{
    if (argc != 4) {
        fprintf(stderr, "usage: %s PARAMS COUNT SEED\n", argv[0]);
        return 2;
    }
    game_params *params = thegame.default_params();
    thegame.decode_params(params, argv[1]);
    const char *problem = thegame.validate_params(params, true);
    if (problem) {
        fprintf(stderr, "%s: %s\n", argv[1], problem);
        return 1;
    }
    char *shown = thegame.encode_params(params, false);
    random_state *rs = random_new(argv[3], strlen(argv[3]));
    for (int i = atoi(argv[2]); i > 0; i--) {
        char *aux = NULL;
        const char *error = NULL;
        char *desc = thegame.new_desc(params, rs, &aux, false);
        game_state *state = thegame.new_game(NULL, params, desc);
        char *move = thegame.solve(state, state, aux, &error);
        if (!move) {
            fprintf(stderr, "%s:%s: %s\n", shown, desc, error ? error : "no answer");
            return 1;
        }
        printf("%s:%s\t%s\n", shown, desc, move);
        fflush(stdout);
        thegame.free_game(state);
        sfree(move);
        sfree(desc);
        sfree(aux);
    }
    return 0;
}
