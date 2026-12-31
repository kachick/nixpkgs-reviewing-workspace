{
  buildGo127Module,
  makeBinaryWrapper,
  lib,
  gh,
}:
buildGo127Module {
  pname = "watch-report";
  version = "0.1.0";

  __structuredAttrs = true;

  src = lib.fileset.toSource {
    root = ../../.;
    fileset = lib.fileset.unions [
      ../../go.mod
      ../../internal/reviewmeta
      ./.
    ];
  };

  vendorHash = null;

  subPackages = [ "pkgs/watch-report" ];

  nativeBuildInputs = [
    makeBinaryWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/watch-report" \
      --prefix PATH : ${
        lib.makeBinPath [
          gh
        ]
      }
  '';

  env.CGO_ENABLED = "0";

  meta = {
    description = "Watch nixpkgs-review jobs and update a report issue as results arrive";
    mainProgram = "watch-report";
  };
}
