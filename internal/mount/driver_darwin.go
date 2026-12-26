package mount

/*
#cgo LDFLAGS: -framework Foundation
#include <stddef.h>
int peerfold_fskit_status(char *message, size_t capacity);
*/
import "C"

import "fmt"

func checkPlatformDriver() error {
	var message [1024]C.char
	if result := C.peerfold_fskit_status(&message[0], C.size_t(len(message))); result != 0 {
		return fmt.Errorf("%s", C.GoString(&message[0]))
	}
	return nil
}
