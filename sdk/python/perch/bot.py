"""Perch, a Starter Bot, in Python: the same eleven rules as the Go Perch
(starterbots/perch/perch.go), plain code with no rule engine. Read
Decide top to bottom: the first rule that fits the spot makes the move.
Under the rules sits a short classifier, which reads from the State only
what the rules ask about: the street, what the players before Perch did,
its position, how strong its hand is, and the price of a call.

It plays the same moves as the Go Perch on the same States, only slower.
Perch is meant to be read and copied, not to win: it gives up chips to
stay simple. It is written for six-seat tables, and is not meant for
heads-up.

pybot.wasm runs it: bot.py and sdk.py go in the bot's data folder, beside
stdlib.zip (docs/python.md says how).
"""

import sdk
from sdk import PREFLOP, FLOP


def act(buf):
    return decide(sdk.State(buf))


def decide(s):
    """Perch's move: the eleven rules, in order."""
    x = classify(s)

    if x.preflop:
        # Rule 1: open the top 18%. Nobody has bet yet (everyone before
        # Perch folded): with a hand in the top 18% of starting hands,
        # raise to 2.5 big blinds, the usual size for a first raise. The
        # rest are folded by rule 9: coming in with a weak hand, with
        # players still to act behind, loses more than it wins. (An
        # all-in for less than a raise, called or not, counts as no bet
        # here.)
        if x.action == UNOPENED and x.top <= 0.18:
            return s.raise_to(sdk.go_round(2.5 * s.big_blind))

        # Rule 2: raise limpers with the top 18%. One or more players
        # just called the big blind (limped) and nobody raised. Limpers
        # usually hold middling hands, so the same good hands that open
        # raise them: to 3 big blinds, plus 1 more for each limper, so
        # each of them has to pay more to see the flop.
        if x.action == LIMPED and x.top <= 0.18:
            return s.raise_to((3 + x.limpers) * s.big_blind)

        # Rule 3: 3-bet the top 5% in position. One player has raised
        # (an open) and Perch will act after the raiser on every later
        # street. With the very best hands, raise again (a 3-bet) to 3
        # times the raise: the strong hand wants more chips in the pot,
        # and acting last makes the rest of the hand easier to play.
        if x.action == OPEN and x.in_position and x.top <= 0.05:
            return s.raise_to(3 * x.faced)

        # Rule 4: 3-bet the top 5% out of position. The same hands as
        # rule 3, but Perch will act before the raiser after the flop.
        # Raise a little more, 3.5 times: acting first is a handicap, so
        # Perch charges more now to make the raiser fold more often, or
        # to have the bigger hand when they don't.
        if x.action == OPEN and not x.in_position and x.top <= 0.05:
            return s.raise_to(sdk.go_round(3.5 * x.faced))

        # Rule 5: call an open with the next 7%. Facing one raise, the
        # hands just below the 3-bet hands (inside the top 12%) are good
        # enough to see a flop but not to raise with: call.
        if x.action == OPEN and x.top <= 0.12:
            return s.check_or_call()

        # Rule 6: the big blind defends wider. In the big blind, Perch
        # already has a big blind in the pot, so a call costs less than
        # it does from any other seat, and the price is better. Call a
        # raise with anything in the top 25%. (Usually the big blind
        # acts last and the call ends the betting, but not always: a
        # player who limped before the raise can still raise again.)
        if x.action == OPEN and x.big_blind and x.top <= 0.25:
            return s.check_or_call()

        # Rule 7: all-in with the top 3%. Facing a 3-bet or more (the
        # raises keep coming), only the very top hands are worth going
        # on with as a raise: put every chip in. That can be up to 400
        # big blinds at a deep table, so this rule makes the biggest
        # swings Perch has.
        if x.action == THREE_BET_PLUS and x.top <= 0.03:
            return s.all_in()

        # Rule 8: call a 3-bet or more with the next 3%. The hands just
        # below the all-in hands (inside the top 6%) call, and see the
        # flop.
        if x.action == THREE_BET_PLUS and x.top <= 0.06:
            return s.check_or_call()

        # Rule 9: fold the rest. Every other hand before the flop is
        # folded, or checked when checking is free (the big blind when
        # everyone just called).
        return s.check_or_fold()

    # Rule 10: bet or raise a strong hand. After the flop, Perch reads
    # its hand as its chance to win against one random hand (the
    # classifier works it out). Above 65% the hand is strong: bet, or
    # raise a bet, by two-thirds of the pot, to be paid by worse hands.
    # (When a raise isn't possible, because someone is all-in, this
    # calls.)
    if x.equity > 0.65:
        return s.raise_pot(2.0 / 3)

    # Rule 11: bet the flop once after raising before it. Perch made the
    # last raise before the flop, and nobody has bet on the flop yet:
    # bet half the pot whatever it holds (a continuation bet). The
    # others often missed the flop and fold, and the raise before the
    # flop has said Perch is strong.
    if s.round == FLOP and x.raised_last_preflop and not x.bet_this_street:
        return s.raise_pot(0.5)

    # No rule fits: play the odds. With nothing to call, check. Facing a
    # bet, call when the chance to win is at least the price of the call
    # (the share of the pot, after calling, that the call is), and fold
    # when it is less.
    if s.legal.call == 0:
        return s.check_or_call()
    if x.equity >= x.price:
        return s.check_or_call()
    return s.check_or_fold()


# The betting Perch faces before the flop.
UNOPENED = 0        # no limp and no full raise (rule 1 says why a short all-in counts as none)
LIMPED = 1          # one or more calls of the big blind, no raise
OPEN = 2            # one raise (callers after it included)
THREE_BET_PLUS = 3  # two raises or more: a 3-bet, 4-bet, ...


class Situation:
    """What the rules read of a spot."""
    preflop = False
    action = UNOPENED      # before the flop: UNOPENED, LIMPED, OPEN or THREE_BET_PLUS
    limpers = 0            # calls of the big blind before any raise
    faced = 0              # the chips a call matches: what a 3-bet is 3 times
    in_position = False    # Perch acts after the raiser on the streets after the flop
    big_blind = False      # Perch is the big blind
    top = 1.0              # the hand's band: 0.03 for the top 3%, ... 0.25, or 1 for the rest
    raised_last_preflop = False  # Perch made the last raise before the flop
    bet_this_street = False      # someone has bet in this round, even all-in for less than a raise
    equity = 0.0           # after the flop: the chance to win against one random hand
    price = 0.0            # a call's share of the pot after calling


def classify(s):
    """Read the spot with the sdk module's helpers. A raise is a full
    raise: an all-in for less than a full raise doesn't count, so after
    an open and a short shove Perch still faces one raise."""
    x = Situation()
    x.preflop = s.round == PREFLOP
    x.limpers = s.limpers()
    x.faced = s.in_round + s.legal.call
    x.in_position = s.in_position()
    x.big_blind = s.is_big_blind()
    x.top = top_of(s.hole)
    x.raised_last_preflop = s.last_raiser(PREFLOP) == s.seat
    x.bet_this_street = s.facing()  # any bet or raise, an all-in for less included
    x.price = s.price()
    raises = s.full_raises()
    if raises >= 2:
        x.action = THREE_BET_PLUS
    elif raises == 1:
        x.action = OPEN
    elif x.limpers > 0:
        x.action = LIMPED
    if not x.preflop:
        x.equity = s.equity(300)  # 300 random deals: a few hundred is plenty for a decision
    return x


# The starting hands Perch plays, best first, in bands by how much of all
# starting hands each band and the bands above it cover. A hand is ranked
# by its chance to win against one random hand with the whole board to
# come, so pairs rank high: the top 3% is 99 and better. Two ranks, high
# first, then "s" for the same suit or "o" for two suits; a pair is just
# its ranks. Every hand not listed is in no band.
BANDS = [
    (0.03, "AA KK QQ JJ TT 99"),
    (0.05, "88 AKs AQs 77 AJs"),
    (0.06, "AKo ATs"),
    (0.12, "AQo AJo KQs 66 A9s ATo KJs A8s KTs KQo A7s"),
    (0.18, "A9o KJo 55 QJs K9s A5s A8o A6s KTo QTs A4s"),
    (0.25, "A7o K8s A3s QJo K9o A6o A5o Q9s JTs K7s A2s QTo"),
]
BAND = {h: top for top, hands in reversed(BANDS) for h in hands.split()}


def top_of(hole):
    """The band of two hole cards: 0.03 for the top 3%, and so on; 1 for
    a hand in no band."""
    hi, lo = sdk.rank(hole[0]), sdk.rank(hole[1])
    if hi < lo:
        hi, lo = lo, hi
    name = sdk.RANKS[hi] + sdk.RANKS[lo]
    if hi != lo:
        name += "s" if sdk.suit(hole[0]) == sdk.suit(hole[1]) else "o"
    return BAND.get(name, 1.0)
