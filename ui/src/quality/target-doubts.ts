import { createDoubt } from "../auto-read";

// Raised when saving or retiring a check target ends with an unknown outcome.
// The targets card and the check card each hold their own copy of the saved
// list; both distrust it and read again, so the check card does not go on
// offering a target that may be gone.
export const resolverTargetsDoubt = createDoubt();
export const httpsTargetsDoubt = createDoubt();
