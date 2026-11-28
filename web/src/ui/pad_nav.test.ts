import { describe, expect, it } from 'vitest';
import { pickCandidate, scoreCandidate, type FocusRect } from './pad_nav';

const rect = (left: number, top: number, right: number, bottom: number): FocusRect => ({
  left,
  top,
  right,
  bottom,
});

const origin = rect(0, 0, 100, 40); // centre (50, 20)

describe('scoreCandidate', () => {
  it('rejects candidates behind the current element', () => {
    expect(scoreCandidate(origin, rect(0, -60, 100, -20), 'down')).toBeNull();
    expect(scoreCandidate(origin, rect(0, 60, 100, 100), 'up')).toBeNull();
    expect(scoreCandidate(origin, rect(160, 0, 260, 40), 'left')).toBeNull();
    expect(scoreCandidate(origin, rect(-260, 0, -160, 40), 'right')).toBeNull();
  });

  it('scores an aligned candidate below lower than a diagonal one', () => {
    const aligned = scoreCandidate(origin, rect(0, 60, 100, 100), 'down');
    const diagonal = scoreCandidate(origin, rect(200, 60, 300, 100), 'down');

    expect(aligned).not.toBeNull();
    expect(diagonal).not.toBeNull();
    expect(aligned!).toBeLessThan(diagonal!);
  });
});

describe('pickCandidate', () => {
  it('picks the nearest element in each direction', () => {
    const candidates = [
      rect(120, 0, 220, 40), // right
      rect(240, 0, 340, 40), // farther right
      rect(0, 60, 100, 100), // below
    ];

    expect(pickCandidate(origin, candidates, 'right')).toBe(0);
    expect(pickCandidate(origin, candidates, 'down')).toBe(2);
    expect(pickCandidate(origin, candidates, 'left')).toBe(-1);
    expect(pickCandidate(origin, candidates, 'up')).toBe(-1);
  });

  it('prefers a candidate straight below over a far diagonal', () => {
    const candidates = [rect(180, 80, 280, 120), rect(10, 70, 110, 110)];
    expect(pickCandidate(origin, candidates, 'down')).toBe(1);
  });
});
