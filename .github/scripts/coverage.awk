# With -coverpkg Go may emit a block once for every test binary.
# A statement is covered if any binary executed its block.
FNR == 1 {
    if ($0 !~ /^mode: (set|count|atomic)$/) {
        invalid = 1
        exit
    }
    next
}
NF != 3 || $2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/ || ($1 in size && size[$1] != $2) {
    invalid = 1
    exit
}
{
    size[$1] = $2
    if ($3 > 0) hit[$1] = 1
}
END {
    for (block in size) {
        total += size[block]
        if (hit[block])
            covered += size[block]
        else if (size[block])
            print "Uncovered: " block " (" size[block] " statements)"
    }
    if (invalid || !total) {
        print "Expected a valid, non-empty Go coverage profile."
        exit 2
    }

    percent = int(10000 * covered / total) / 100
    summary = sprintf("Statement coverage: %d/%d (%g%%). Required: 100%%.", covered, total, percent)
    print summary
    if (ENVIRON["GITHUB_STEP_SUMMARY"] != "")
        print summary >> ENVIRON["GITHUB_STEP_SUMMARY"]
    if (ENVIRON["GITHUB_OUTPUT"] != "")
        print "percent=" percent >> ENVIRON["GITHUB_OUTPUT"]
    if (covered != total) exit 1
}
