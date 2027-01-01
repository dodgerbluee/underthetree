/** Which square of a picture to use: its centre as a share of the width and height, and how far to zoom in. */
export interface Crop { x: number; y: number; zoom: number }

export const wholePicture: Readonly<Crop> = { x: .5, y: .5, zoom: 1 };
export const maxZoom = 4;

const between = (low: number, value: number, high: number) => Math.min(high, Math.max(low, value));

/** The square in the picture's own pixels. It always lies inside the picture. */
export function cropSquare(width: number, height: number, crop: Crop) {
  const size = Math.min(width, height) / between(1, crop.zoom, maxZoom);
  return {
    size,
    left: between(0, crop.x * width - size / 2, width - size),
    top: between(0, crop.y * height - size / 2, height - size)
  };
}

/** Moves the square by a share of its own size, and stops at the picture's edges. */
export function moveCrop(width: number, height: number, crop: Crop, right: number, down: number): Crop {
  const { size, left, top } = cropSquare(width, height, crop);
  const moved = cropSquare(width, height, {
    zoom: crop.zoom, x: (left + size / 2 + right * size) / width, y: (top + size / 2 + down * size) / height
  });
  return { zoom: crop.zoom, x: (moved.left + size / 2) / width, y: (moved.top + size / 2) / height };
}

export function drawCrop(canvas: HTMLCanvasElement, image: ImageBitmap, crop: Crop) {
  const context = canvas.getContext('2d');
  if (!context) return false;
  const { left, top, size } = cropSquare(image.width, image.height, crop);
  context.fillStyle = '#fff';
  context.fillRect(0, 0, canvas.width, canvas.height);
  context.drawImage(image, left, top, size, size, 0, 0, canvas.width, canvas.height);
  return true;
}
