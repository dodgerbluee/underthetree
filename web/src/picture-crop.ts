import { AfterViewInit, ChangeDetectionStrategy, Component, ElementRef, EventEmitter, Input, OnChanges, Output, ViewChild } from '@angular/core';
import { FormsModule } from '@angular/forms';
import { Crop, drawCrop, maxZoom, moveCrop, wholePicture } from './crop';

const arrows: Record<string, [number, number]> = { ArrowLeft: [-.05, 0], ArrowRight: [.05, 0], ArrowUp: [0, -.05], ArrowDown: [0, .05] };

/** Shows what a picture will look like, and lets people move and enlarge it. */
@Component({
  selector: 'picture-crop',
  changeDetection: ChangeDetectionStrategy.Eager,
  imports: [FormsModule],
  template: `
    <canvas #canvas class="crop-canvas" width="480" height="480" tabindex="0" role="application"
      aria-label="Your picture. Drag it or use the arrow keys to move it."
      (pointerdown)="start($event)" (pointermove)="drag($event)" (pointerup)="from = undefined" (pointercancel)="from = undefined"
      (keydown)="key($event)"></canvas>
    <label>Zoom <input name="zoom" type="range" min="1" [max]="maxZoom" step="0.05" [ngModel]="crop.zoom" (ngModelChange)="cropChange.emit({ x: crop.x, y: crop.y, zoom: +$event })"></label>`
})
export class PictureCrop implements AfterViewInit, OnChanges {
  @Input({ required: true }) image!: ImageBitmap;
  @Input() crop: Crop = wholePicture;
  @Output() cropChange = new EventEmitter<Crop>();
  @ViewChild('canvas', { static: true }) canvas!: ElementRef<HTMLCanvasElement>;
  readonly maxZoom = maxZoom;
  from?: { x: number; y: number };

  ngOnChanges() { this.draw(); }
  ngAfterViewInit() { this.draw(); }

  private draw() { drawCrop(this.canvas.nativeElement, this.image, this.crop); }

  private move(right: number, down: number) {
    this.cropChange.emit(moveCrop(this.image.width, this.image.height, this.crop, right, down));
  }

  start(event: PointerEvent) {
    if (!event.isPrimary || event.button !== 0) return;
    this.canvas.nativeElement.setPointerCapture(event.pointerId);
    this.from = { x: event.clientX, y: event.clientY };
  }

  drag(event: PointerEvent) {
    if (!this.from || !event.isPrimary) return;
    const width = this.canvas.nativeElement.clientWidth;
    // The picture follows the finger, so the square goes the other way.
    this.move((this.from.x - event.clientX) / width, (this.from.y - event.clientY) / width);
    this.from = { x: event.clientX, y: event.clientY };
  }

  key(event: KeyboardEvent) {
    const step = arrows[event.key];
    if (!step) return;
    event.preventDefault();
    this.move(...step);
  }
}
