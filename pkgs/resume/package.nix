{
  buildGo127Module,
  makeBinaryWrapper,
  lib,
  gh,
  coreutils,
  betterleaks,
}:
buildGo127Module {
  pname = "resume";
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

  subPackages = [ "pkgs/resume" ];

  nativeBuildInputs = [
    makeBinaryWrapper
  ];

  postInstall = ''
    wrapProgram "$out/bin/resume" \
      --prefix PATH : ${
        lib.makeBinPath [
          gh
          coreutils
          betterleaks
        ]
      }
  '';

  env.CGO_ENABLED = "0";

  meta = {
    description = "Resume to track a running job in console";
    mainProgram = "resume";
  };
}
