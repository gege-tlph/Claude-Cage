package cage

import "errors"

// ErrTemplateLater: the base template is in use, or the computer runs on its
// battery. Nothing was done, and a later try can succeed.
var ErrTemplateLater = errors.New("the base template is in use or the computer is on battery power")
