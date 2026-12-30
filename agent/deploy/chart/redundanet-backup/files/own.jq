# One kind's list as the cluster gives it, without the Secret this pod's
# identity came from: the phrase's, the seat's, or the issuer's. Called
# with phrase, seat and issuer, the three names, each of them empty or not.
if .kind == "SecretList" then
  .items |= map(select(.metadata.name as $n |
    (($phrase != "" and $n == $phrase) or ($seat != "" and $n == $seat) or ($issuer != "" and $n == $issuer)) | not))
else . end
