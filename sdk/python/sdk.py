"""The Python side of the Go package sdk: a bot's State, its moves, and
the helpers that read the betting, for a bot that runs in pybot.wasm.

    import sdk

    def act(buf):
        s = sdk.State(buf)
        if s.legal.check:
            return s.check_or_call()
        return s.check_or_fold()

act gets the State as bytes, in the layout docs/abi.md gives; sdk.State
reads it. A move is a pair (kind, to), what act returns: s.check_or_call()
and the others make one that is legal. Names follow the Go package's, in
Python's spelling: State.Legal.MinTo is s.legal.min_to, s.FullRaises()
is s.full_raises(). The helpers do what their Go twins do, number for
number, so a bot ported from Go plays the same moves; read the Go
package's comments (sdk/bot.go, sdk/betting.go, sdk/cards.go) for the
detail.

Two things work differently in Python, and the helpers take care of
them. Python's round() rounds halves to even (round(2.5) is 2), Go's
math.Round away from zero (3): go_round is Go's. And a seat's random
numbers come from the table, through the module botrand: s.rand draws
them as Go's State.Rand does, so s.equity() gives the Go answer.
"""

import struct

import botrand

# The betting rounds.
PREFLOP, FLOP, TURN, RIVER = 0, 1, 2, 3
# The kinds of move: act returns (kind, to), to being a raise's total.
FOLD, CHECK, CALL, RAISE = 0, 1, 2, 3

RANKS, SUITS = "23456789TJQKA", "cdhs"


def rank(card):
    """A card's rank, 0 (the deuce) to 12 (the ace)."""
    return card >> 2


def suit(card):
    """A card's suit, 0 to 3: clubs, diamonds, hearts, spades."""
    return card & 3


def card_name(card):
    """A card as two letters: "As", "Td"."""
    return RANKS[card >> 2] + SUITS[card & 3]


def go_round(x):
    """x rounded as Go's math.Round rounds it: halves away from zero.
    Python's round(2.5) is 2; go_round(2.5) is 3."""
    n = int(x)
    if abs(x - n) >= 0.5:
        n += 1 if x > 0 else -1
    return n


class Seat:
    """One chair as every seat sees it."""
    __slots__ = ("stack", "in_round", "folded")

    def __init__(self, stack, in_round, folded):
        self.stack, self.in_round, self.folded = stack, in_round, folded


class Event:
    """One move: the chair that made it, the round, its kind, the chair's
    chips in the round after it (to) and the chips it added (cost)."""
    __slots__ = ("seat", "round", "kind", "to", "cost")

    def __init__(self, seat, round_, kind, to, cost):
        self.seat, self.round, self.kind, self.to, self.cost = seat, round_, kind, to, cost


class Legal:
    """The moves open to you: fold and check (bools), call (the chips a
    call adds, 0 when there is nothing to call), and the range a bet or
    raise can go to, min_to to max_to (both 0 when none is possible)."""
    __slots__ = ("fold", "check", "call", "min_to", "max_to")

    def __init__(self, fold, check, call, min_to, max_to):
        self.fold, self.check, self.call, self.min_to, self.max_to = fold, check, call, min_to, max_to

    def can_raise(self):
        return self.max_to > 0


class SeatEnd:
    """One chair at the end of an earlier hand: whether it showed its
    cards at a showdown, the cards if it did, and the chips it won."""
    __slots__ = ("shown", "cards", "won")

    def __init__(self, shown, cards, won):
        self.shown, self.cards, self.won = shown, cards, won


class HandEnd:
    """How an earlier hand at your table ended (Go's HandEnd)."""
    __slots__ = ("hand", "button", "hole", "board", "history", "seats")


def _events(w, o, n):
    return [Event(w[i], w[i + 1], w[i + 2], w[i + 3], w[i + 4]) for i in range(o, o + 5 * n, 5)]


class Rand:
    """A seat's random source: the table's numbers, as Go's State.Rand
    draws them (a batch of 256 at a time, kept for the next decision of
    the same source), so the same seed gives the Go answers."""

    _buf, _next, _gen = [], 0, 0

    def __init__(self, gen):
        if gen != Rand._gen:
            Rand._buf, Rand._next, Rand._gen = [], 0, gen

    def uint64(self):
        """The next number, 0 to 2**64-1."""
        if Rand._next == len(Rand._buf):
            Rand._buf, Rand._next = botrand.draw(256), 0
        Rand._next += 1
        return Rand._buf[Rand._next - 1]

    def int_n(self, n):
        """A number 0 to n-1, as Go's Rand.IntN(n) picks it."""
        if n <= 0:
            raise ValueError(f"int_n needs n above 0, not {n}")
        if n & (n - 1) == 0:
            return self.uint64() & (n - 1)
        p = self.uint64() * n
        if p & 0xFFFFFFFFFFFFFFFF < n:
            thresh = (0x10000000000000000 - n) % n
            while p & 0xFFFFFFFFFFFFFFFF < thresh:
                p = self.uint64() * n
        return p >> 64


class State:
    """Everything your seat can see when it is to act, read from the bytes
    act gets. The fields are Go's State's: hand, seat, button, round, hole
    (two cards), board (none, 3, 4 or 5 cards), pot, stack and in_round
    (your own seat's), seats (every chair: Seat), legal (Legal), history
    (this hand's moves: Event), ended (earlier hands: HandEnd), big_blind
    and rand (Rand)."""

    def __init__(self, buf):
        w = struct.unpack_from(f"<{len(buf) // 4}i", buf)
        self.hand, self.seat, self.round = w[0], w[1], w[2]
        self.hole = (w[3], w[4])
        self.board = list(w[6:6 + w[5]])
        self.pot = w[11]
        self.legal = Legal(w[12] != 0, w[13] != 0, w[14], w[15], w[16])
        self.big_blind, self.button = w[17], w[18]
        ns, nh = w[19], w[20]
        self.rand = Rand(w[21])
        self.seats = [Seat(w[o], w[o + 1], w[o + 2] != 0) for o in range(22, 22 + 3 * ns, 3)]
        me = self.seats[self.seat]
        self.stack, self.in_round = me.stack, me.in_round
        o = 22 + 3 * ns
        self.history = _events(w, o, nh)
        o += 5 * nh
        self.ended = []
        if o < len(w):
            m, o = w[o], o + 1
            for _ in range(m):
                h = HandEnd()
                h.hand, h.button, h.hole = w[o], w[o + 1], (w[o + 2], w[o + 3])
                h.board = list(w[o + 5:o + 5 + w[o + 4]])
                hs, he = w[o + 10], w[o + 11]
                o += 12
                h.seats = [SeatEnd(w[i] != 0, (w[i + 1], w[i + 2]), w[i + 3]) for i in range(o, o + 4 * hs, 4)]
                o += 4 * hs
                h.history = _events(w, o, he)
                o += 5 * he
                self.ended.append(h)

    # Moves. Each is legal: a raise is moved into the legal range, and
    # where no raise is possible it checks or calls.

    def check_or_call(self):
        """Check if you can, else call."""
        if self.legal.check:
            return CHECK, 0
        if self.legal.call > 0:
            return CALL, 0
        return FOLD, 0

    def check_or_fold(self):
        """Check if you can, else fold."""
        if self.legal.check or not self.legal.fold:
            return self.check_or_call()
        return FOLD, 0

    def raise_to(self, to):
        """Bet or raise to `to` chips in this round."""
        if not self.legal.can_raise():
            return self.check_or_call()
        return RAISE, min(max(to, self.legal.min_to), self.legal.max_to)

    def raise_pot(self, f):
        """Bet or raise by f times the pot after calling: 0.5 is half pot."""
        extra = go_round(f * (self.pot + self.legal.call))
        return self.raise_to(self.in_round + self.legal.call + extra)

    def all_in(self):
        """Every chip in: a raise to legal.max_to, or a call."""
        return self.raise_to(self.legal.max_to)

    # The betting so far. Only a full raise counts as a raise: one by at
    # least as much as the last bet or raise (sdk/betting.go says why).

    def facing(self):
        """Whether another seat has bet or raised this round since your
        last move in it. The blinds are not bets."""
        for e in reversed(self.history):
            if e.round != self.round or e.seat == self.seat:
                return False
            if e.kind == RAISE:
                return True
        return False

    def _betting(self, r):
        raises, last, calls, raised = 0, -1, 0, False
        high = self.big_blind if r == PREFLOP else 0
        step = self.big_blind
        for e in self.history:
            if e.round != r:
                continue
            if e.kind == RAISE:
                raised = True
                if e.to - high >= step:
                    raises, last, step = raises + 1, e.seat, e.to - high
                high = max(high, e.to)
            elif e.kind == CALL and not raised:
                calls += 1
        return raises, last, calls

    def full_raises(self):
        """How many full raises this round, your own included."""
        return self._betting(self.round)[0]

    def last_raiser(self, r):
        """The chair that made the last full raise in round r; -1 if none."""
        return self._betting(r)[1]

    def limpers(self):
        """How many called the big blind before anyone raised."""
        return self._betting(PREFLOP)[2]

    def _postflop_order(self, chair):
        n = len(self.seats)
        if n == 2:
            return 1 - (chair - self.button + n) % n
        return (chair - self.button - 1 + n) % n

    def in_position(self):
        """Whether you act after this round's last full raiser after the
        flop. False when no one has raised, or you raised last."""
        last = self.last_raiser(self.round)
        return last >= 0 and last != self.seat and self._postflop_order(self.seat) > self._postflop_order(last)

    def is_big_blind(self):
        """Whether your seat is the big blind."""
        n = len(self.seats)
        if n == 2:
            return self.seat != self.button
        return self.seat == (self.button + 2) % n

    def price(self):
        """A call's share of the pot once called; 0 with nothing to call."""
        c = self.legal.call
        if c == 0:
            return 0.0
        return c / (self.pot + c)

    def equity(self, samples):
        """The share of pots your hand would win against one random hand,
        the rest of the board dealt at random, over `samples` random deals
        from s.rand: Go's Equity, the same answer for the same seed."""
        if samples < 1:
            raise ValueError(f"equity needs at least 1 sample, not {samples} (a few hundred is plenty)")
        used = set(self.hole) | set(self.board)
        deck = [c for c in range(52) if c not in used]
        hole, board = list(self.hole), self.board
        need = 7 - len(board)
        int_n, size = self.rand.int_n, len(deck)
        won = 0.0
        for _ in range(samples):
            for i in range(need):
                j = i + int_n(size - i)
                deck[i], deck[j] = deck[j], deck[i]
            full = board + deck[2:need]
            mine, theirs = strength(hole + full), strength(deck[:2] + full)
            if mine > theirs:
                won += 1
            elif mine == theirs:
                won += 0.5
        return won / samples


# Hand strength: Go's engine.Strength, the same numbers. Higher wins and
# equal ties; the category is strength >> 26.

HIGH_CARD, PAIR, TWO_PAIR, TRIPS, STRAIGHT, FLUSH, FULL_HOUSE, QUADS, STRAIGHT_FLUSH = range(9)


def _straight_high(mask):
    m = (mask << 1) | ((mask >> 12) & 1)  # bit 0: the ace playing low
    run = m & (m >> 1) & (m >> 2) & (m >> 3) & (m >> 4)
    return run.bit_length() + 2 if run else -1


def _top(mask, n):
    while mask.bit_count() > n:
        mask &= mask - 1
    return mask


def strength(cards):
    """The showdown value of the best five of 5 to 7 cards."""
    suits = [0, 0, 0, 0]
    count = [0] * 13
    for c in cards:
        r = c >> 2
        suits[c & 3] |= 1 << r
        count[r] += 1
    for m in suits:
        if m.bit_count() >= 5:
            hi = _straight_high(m)
            if hi >= 0:
                return STRAIGHT_FLUSH << 26 | hi
            return FLUSH << 26 | _top(m, 5)
    every = suits[0] | suits[1] | suits[2] | suits[3]
    quad = trip1 = trip2 = pair1 = pair2 = -1
    for r in range(12, -1, -1):
        k = count[r]
        if k == 4:
            quad = r
        elif k == 3:
            if trip1 < 0:
                trip1 = r
            elif trip2 < 0:
                trip2 = r
        elif k == 2:
            if pair1 < 0:
                pair1 = r
            elif pair2 < 0:
                pair2 = r
    if quad >= 0:
        return QUADS << 26 | quad << 4 | ((every & ~(1 << quad)).bit_length() - 1)
    if trip1 >= 0 and (trip2 >= 0 or pair1 >= 0):
        return FULL_HOUSE << 26 | trip1 << 4 | max(trip2, pair1)
    hi = _straight_high(every)
    if hi >= 0:
        return STRAIGHT << 26 | hi
    if trip1 >= 0:
        return TRIPS << 26 | trip1 << 13 | _top(every & ~(1 << trip1), 2)
    if pair2 >= 0:
        return TWO_PAIR << 26 | pair1 << 17 | pair2 << 13 | _top(every & ~(1 << pair1 | 1 << pair2), 1)
    if pair1 >= 0:
        return PAIR << 26 | pair1 << 13 | _top(every & ~(1 << pair1), 3)
    return HIGH_CARD << 26 | _top(every, 5)
