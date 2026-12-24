# One kind's list as the cluster gives it, without the Secret this pod's
# identity came from: the phrase's, or the seat's. Called with phrase and
# seat, the two names, either of them empty.
if .kind == "SecretList" then
  .items |= map(select(.metadata.name as $n | (($phrase != "" and $n == $phrase) or ($seat != "" and $n == $seat)) | not))
else . end
