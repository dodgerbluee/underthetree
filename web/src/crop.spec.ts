import { expect, test } from 'vitest';
import { cropSquare, moveCrop, wholePicture } from './crop';

test('it starts with the largest square in the middle', () => {
  expect(cropSquare(400, 200, wholePicture)).toEqual({ size: 200, left: 100, top: 0 });
  expect(cropSquare(200, 400, wholePicture)).toEqual({ size: 200, left: 0, top: 100 });
});

test('zooming in keeps the middle', () => {
  expect(cropSquare(400, 200, { ...wholePicture, zoom: 2 })).toEqual({ size: 100, left: 150, top: 50 });
});

test('the square never leaves the picture', () => {
  for (const crop of [{ x: -3, y: 9, zoom: 1 }, { x: 1, y: 1, zoom: 4 }, { x: 0, y: 0, zoom: .1 }, { x: .5, y: .5, zoom: 99 }]) {
    const { size, left, top } = cropSquare(300, 200, crop);
    expect(Math.min(left, top)).toBeGreaterThanOrEqual(0);
    expect(left + size).toBeLessThanOrEqual(300);
    expect(top + size).toBeLessThanOrEqual(200);
    expect(size).toBeGreaterThanOrEqual(50);
  }
});

test('moving past an edge stops there, and comes straight back', () => {
  const edge = moveCrop(400, 200, wholePicture, 9, 0);
  expect(cropSquare(400, 200, edge).left).toBe(200);
  expect(cropSquare(400, 200, moveCrop(400, 200, edge, -.25, 0)).left).toBe(150);
});
