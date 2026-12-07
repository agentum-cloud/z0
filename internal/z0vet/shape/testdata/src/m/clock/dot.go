package clock

import . "time"

func dot() Time { return Now() } // want `reads the clock \(time.Now\)`
