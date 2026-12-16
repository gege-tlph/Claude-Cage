/*
 * Cage workbench display, based on noVNC Display.
 * Licensed under MPL 2.0 (see LICENSE.txt)
 */

import Display from './display.js';

const screenRatio = () =>
    (typeof window !== 'undefined' && window.devicePixelRatio > 0 ? window.devicePixelRatio : 1);

// The scale at which each framebuffer pixel covers one screen pixel, or 0
// when the framebuffer was not sized for this container on this screen. The
// workbench sizes it as floor(container × ratio): up to one screen pixel short.
export function cagePixelScale(fbWidth, fbHeight, width, height, ratio = screenRatio()) {
    if (!(fbWidth > 0 && fbHeight > 0 && width > 0 && height > 0 && ratio > 0)) return 0;
    const fits = (fb, css) => fb <= css * ratio + 0.01 && fb >= css * ratio - 2;
    return fits(fbWidth, width) && fits(fbHeight, height) ? 1 / ratio : 0;
}

// A browser smooths a canvas whose size or position falls between screen
// pixels, as at 125% or 150% scaling or in a pane of odd width, and the whole
// picture blurs. Nearest sampling keeps a 1:1 framebuffer sharp; a scaled one
// (a resize in progress, a fixed density) keeps smoothing.
export function cageSampling(canvas, exact) {
    const value = exact ? 'pixelated' : '';
    if (canvas.style.imageRendering !== value) canvas.style.imageRendering = value;
}

export default class CageDisplay extends Display {
    autoscale(containerWidth, containerHeight) {
        const vp = this._viewportLoc;
        const exact = cagePixelScale(vp.w, vp.h, containerWidth, containerHeight);
        if (exact) this._rescale(exact);
        else super.autoscale(containerWidth, containerHeight);
        cageSampling(this._target, exact);
    }

    // A WebView keeps a canvas's pixels until the element is collected, which
    // a disconnected viewer can long outlive. Release the backbuffer and the
    // images still decoding, so a late load draws nothing. The visible canvas
    // can become the workbench's frozen last frame: releaseTarget() decides
    // once the disconnect has been reported.
    dispose() {
        for (const action of this._renderQ) {
            if (action.type === 'img') {
                action.img.removeEventListener('load', this._resumeRenderQ);
                action.img._noVNCDisplay = null;
            } else if (action.type === 'frame') {
                // Close each undrawn video frame once, a late one on arrival.
                // The callback holds the pending frame only, not this display.
                const pending = action.frame;
                if (pending.ready) pending.frame.close();
                else pending.promise.then(() => pending.frame?.close());
            }
        }
        this._renderQ = [];
        // End the flush the viewer may wait for; rfb.js does not resume a
        // viewer that is no longer connected.
        const resolve = this._flushResolve;
        this._flushPromise = null;
        this._flushResolve = null;
        if (resolve) resolve();
        this._backbuffer.width = 0;
        this._backbuffer.height = 0;
    }

    // The visible canvas is released unless the page took it (it is still in
    // the document, as the frozen frame); the page releases that one when it
    // lets it go.
    releaseTarget() {
        if (this._target.isConnected) return;
        this._target.width = 0;
        this._target.height = 0;
    }
}
