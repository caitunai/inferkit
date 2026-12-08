package imagefilter

import (
	"context"
	"errors"
	"fmt"
	"image"

	"github.com/corona10/goimagehash"

	"github.com/caitun/inferkit/services/imagetiming"
)

// ErrPerceptualHash identifies a failure to fingerprint the prepared image.
var ErrPerceptualHash = errors.New("image perceptual hash failed")

func (d Detector) preparePHash(ctx context.Context, data []byte, tensor []float32) (phash string, returnErr error) {
	size, err := d.prepare(ctx, data, tensor)
	if err != nil {
		return "", errors.Join(ErrPreprocess, err)
	}
	done := imagetiming.Measure(ctx, imagetiming.PerceptualHash)
	defer func() { done(returnErr) }()
	if err = ctx.Err(); err != nil {
		return "", errors.Join(ErrPerceptualHash, err)
	}
	hash, err := goimagehash.PerceptionHash(tensorContent(tensor, size))
	if err = errors.Join(err, ctx.Err()); err != nil {
		return "", errors.Join(ErrPerceptualHash, err)
	}
	return fmt.Sprintf("%016x", hash.GetHash()), nil
}

// Copy the bounded content pixels once into RGBA for goimagehash's fast resize path.
// Both preprocessors already applied orientation and composited transparency.
func tensorContent(tensor []float32, size image.Point) *image.RGBA {
	img := image.NewRGBA(image.Rectangle{Max: size})
	left, top := (imageSize-size.X)/2, (imageSize-size.Y)/2
	for y := range size.Y {
		start := (top+y)*imageSize + left
		for x := range size.X {
			in, out := start+x, y*img.Stride+x*4
			img.Pix[out] = tensorByte(tensor[in])
			img.Pix[out+1] = tensorByte(tensor[imagePlaneSize+in])
			img.Pix[out+2] = tensorByte(tensor[2*imagePlaneSize+in])
			img.Pix[out+3] = pixelMax
		}
	}
	return img
}

func tensorByte(value float32) byte {
	return byte(value*pixelMax + 0.5)
}
